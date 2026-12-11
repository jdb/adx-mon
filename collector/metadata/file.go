package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/Azure/adx-mon/metrics"
	"github.com/Azure/adx-mon/pkg/logger"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"k8s.io/utils/clock"
)

const (
	// DefaultFilePollInterval is how often a FileMetadata reads its file when no interval is set.
	DefaultFilePollInterval = 15 * time.Second

	// maxFileSize is the size of the largest file a FileMetadata accepts.  A larger file is invalid.
	maxFileSize = 64 * 1024

	// fileRetryDelay is how long a poll waits before it reads again a file whose content changed and is invalid, since a
	// writer may be replacing it.
	fileRetryDelay = 50 * time.Millisecond
)

// fileGauges registers the gauges of a watched file when they are first used, so that a process which imports this
// package without watching a file, such as the ingestor, does not export them.
var fileGauges = sync.OnceValues(func() (enabled, labels prometheus.Gauge) {
	enabled = promauto.NewGauge(prometheus.GaugeOpts{
		Namespace: metrics.Namespace,
		Subsystem: "collector",
		Name:      "metadata_file_enabled",
		Help:      "Set to 1 while the collector watches a metadata file",
	})
	labels = promauto.NewGauge(prometheus.GaugeOpts{
		Namespace: metrics.Namespace,
		Subsystem: "collector",
		Name:      "metadata_file_labels",
		Help:      "Number of labels in use from the watched metadata file",
	})
	return enabled, labels
})

// FileMetadata watches a file of labels that may change while the collector runs and exposes its latest labels in a
// concurrency-safe manner.  The file holds one JSON object whose values are all strings, for example
// {"environment": "maintenance"}.  It is read by its path at every poll, so a file whose directory is swapped through a
// symbolic link, as in a mounted ConfigMap, is followed.  A file that is missing, unreadable or not a regular file, or
// whose content is invalid, has no labels, but a poll that finds changed content invalid keeps the labels until it
// reads the file once more.  The watcher implements the service.Component interface via the Open and Close methods.
type FileMetadata struct {
	path     string
	interval time.Duration
	clock    clock.WithTicker

	labels atomic.Pointer[map[string]string]

	// data is the content a poll compares the file with, and err the last error logged until a valid read or Close
	// clears it.  Open and Close use them, and the polling goroutine between the two.
	data []byte
	err  string

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewFileMetadata creates a FileMetadata that reads the file at path every interval, or every
// DefaultFilePollInterval when interval is not positive.
func NewFileMetadata(path string, interval time.Duration) *FileMetadata {
	return newFileMetadata(path, interval, clock.RealClock{})
}

func newFileMetadata(path string, interval time.Duration, clk clock.WithTicker) *FileMetadata {
	if interval <= 0 {
		interval = DefaultFilePollInterval
	}
	return &FileMetadata{path: path, interval: interval, clock: clk}
}

// Open reads the file once, without waiting, so that the labels of a valid file are in place when it returns, and then
// again every interval until Close, or until ctx ends.  The first read is not repeated after fileRetryDelay: a file
// missing, unreadable or invalid at that read has no labels until a poll finds it valid, so a writer should replace the
// file atomically, by a rename, as a mounted ConfigMap does.  Like the node watcher, Open does nothing while the
// watcher is open, even after ctx is cancelled, and after Close opens it again as a new one.  On a watcher that is not
// open, a ctx already ended at the call makes Open return its error, read nothing and leave the watcher as it was.
func (f *FileMetadata) Open(ctx context.Context) error {
	if f.cancel != nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, f.cancel = context.WithCancel(ctx)
	f.poll(ctx, false)

	enabled, _ := fileGauges()
	enabled.Set(1)
	logger.Infof("Watching metadata file %s every %s, labels read: %d", f.path, f.interval, len(f.values()))

	ticker := f.clock.NewTicker(f.interval)
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C():
				if f.poll(ctx, true) {
					logger.Infof("Metadata file %s changed, labels read: %d", f.path, len(f.values()))
				}
			}
		}
	}()
	return nil
}

// Close stops reading the file.  It does nothing when the watcher is not open.  The labels in place stay until the
// watcher is opened again.
func (f *FileMetadata) Close() error {
	if f.cancel == nil {
		return nil
	}
	f.cancel()
	f.wg.Wait()
	// The next Open reads, decodes and logs the file as a first Open does.
	f.cancel, f.data, f.err = nil, nil, ""

	enabled, _ := fileGauges()
	enabled.Set(0)
	return nil
}

// values returns the labels in place.  The map must not be modified.
func (f *FileMetadata) values() map[string]string {
	if labels := f.labels.Load(); labels != nil {
		return *labels
	}
	return nil
}

// poll stores changed content's labels, none if missing or invalid.  It returns true when it publishes labels decoded
// from valid content.  With retry, when it finds changed content invalid, it keeps the labels in place and reads the
// file once more after fileRetryDelay; if ctx ends during that wait, poll returns and changes nothing, unless the delay
// is over too and select takes that arm.
func (f *FileMetadata) poll(ctx context.Context, retry bool) bool {
	data, err := f.read()
	// f.data is nil before the first read and after a failed one, and bytes.Equal does not tell nil from an empty file.
	if data != nil && f.data != nil && bytes.Equal(data, f.data) {
		return false
	}

	var labels map[string]string
	if err == nil {
		labels, err = decode(data)
	}
	if err != nil && data != nil && retry {
		// The content is invalid: a writer may be replacing the file, so read it once more before giving up on it.
		select {
		case <-ctx.Done():
			return false
		case <-f.clock.After(fileRetryDelay):
		}
		if data, err = f.read(); err == nil {
			labels, err = decode(data)
		}
	}
	f.data = data

	if err != nil {
		f.store(nil)
		if msg := err.Error(); msg != f.err {
			logger.Warnf("Ignoring metadata file %s, the labels mapped from it are empty: %s", f.path, msg)
			f.err = msg
		}
		return false
	}
	f.err = ""
	f.store(labels)
	return true
}

// read returns the content of the file, at most maxFileSize+1 bytes, or nil when the file could not be read or is not
// a regular file.
func (f *FileMetadata) read() ([]byte, error) {
	// O_NONBLOCK keeps the open of a FIFO from waiting for a writer; only a regular file is then read.
	file, err := os.OpenFile(f.path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file: %s", info.Mode())
	}

	data, err := io.ReadAll(io.LimitReader(file, maxFileSize+1))
	if err != nil {
		return nil, err
	}
	return data, nil
}

// decode returns the labels held in the content of the file, which must be at most maxFileSize bytes, UTF-8 and exactly
// one JSON object whose members have distinct names and string values, none of which holds U+FFFD.
func decode(data []byte) (map[string]string, error) {
	if len(data) > maxFileSize {
		return nil, fmt.Errorf("file is larger than %d bytes", maxFileSize)
	}
	if !utf8.Valid(data) {
		return nil, errors.New("content is not valid UTF-8")
	}
	// Pointers tell a JSON null, which encoding/json accepts for a map or a string, from a string.
	var values map[string]*string
	if err := json.Unmarshal(data, &values); err != nil {
		return nil, err
	}
	if values == nil {
		return nil, errors.New("content is not a JSON object")
	}
	if err := checkNames(data); err != nil {
		return nil, err
	}
	labels := make(map[string]string, len(values))
	for key, value := range values {
		if value == nil {
			return nil, fmt.Errorf("value of %q is not a string", key)
		}
		// encoding/json writes U+FFFD for an escape that is not a character, such as half of a surrogate pair.
		if strings.ContainsRune(key+*value, utf8.RuneError) {
			return nil, fmt.Errorf("name or value of %q holds U+FFFD, the replacement character", key)
		}
		labels[key] = *value
	}
	return labels, nil
}

// checkNames refuses a name that occurs more than once in data, one JSON object whose values are strings or nulls:
// json.Unmarshal keeps only the last member of such a name, which may hide a null.
func checkNames(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err := dec.Token(); err != nil {
		return err
	}
	names := make(map[string]bool)
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		name := tok.(string) // within an object, the decoder returns each name as a string
		if names[name] {
			return fmt.Errorf("name %q occurs more than once", name)
		}
		names[name] = true
		if _, err := dec.Token(); err != nil { // its value
			return err
		}
	}
	return nil
}

func (f *FileMetadata) store(labels map[string]string) {
	f.labels.Store(&labels)

	_, gauge := fileGauges()
	gauge.Set(float64(len(labels)))
}
