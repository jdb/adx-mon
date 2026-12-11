package metadata

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	clocktesting "k8s.io/utils/clock/testing"
)

func TestFileMetadata(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// A mounted ConfigMap exposes labels.json as a symbolic link through ..data, a symbolic link to a directory
		// that is swapped on each update.
		dir := t.TempDir()
		swap := func(version, content string) {
			t.Helper()
			require.NoError(t, os.Mkdir(filepath.Join(dir, version), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, version, "labels.json"), []byte(content), 0o644))
			require.NoError(t, os.Symlink(version, filepath.Join(dir, "..data_tmp")))
			require.NoError(t, os.Rename(filepath.Join(dir, "..data_tmp"), filepath.Join(dir, "..data")))
		}
		swap("..v1", `{"environment": "maintenance", "team": "storage"}`)
		path := filepath.Join(dir, "labels.json")
		require.NoError(t, os.Symlink(filepath.Join("..data", "labels.json"), path))

		clk := clocktesting.NewFakeClock(time.Now())
		require.NoError(t, newFileMetadata(path, time.Minute, clk).Close(), "a watcher that was never opened")
		file := newFileMetadata(path, time.Minute, clk)
		defer file.Close()
		require.NoError(t, file.Open(context.Background()))
		require.Equal(t, map[string]string{"environment": "maintenance", "team": "storage"}, file.values())
		require.Equal(t, 1.0, gaugeValue(t, "adxmon_collector_metadata_file_enabled"))
		require.Equal(t, 2.0, gaugeValue(t, "adxmon_collector_metadata_file_labels"))

		poll := func() {
			clk.Step(time.Minute)
			synctest.Wait()
		}

		// Unchanged content keeps the labels in place.
		current := file.labels.Load()
		poll()
		require.Same(t, current, file.labels.Load())

		// A swapped directory is read at the next poll.
		swap("..v2", `{"environment": "production"}`)
		poll()
		require.Equal(t, map[string]string{"environment": "production"}, file.values())
		require.Equal(t, 1.0, gaugeValue(t, "adxmon_collector_metadata_file_labels"))

		// A missing file has no labels.
		require.NoError(t, os.Remove(path))
		poll()
		require.Empty(t, file.values())
		require.Equal(t, 0.0, gaugeValue(t, "adxmon_collector_metadata_file_labels"))

		require.NoError(t, file.Close())
		require.Equal(t, 0.0, gaugeValue(t, "adxmon_collector_metadata_file_enabled"))
	})
}

func TestFileMetadataInvalidContent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "labels.json")
		write := func(content string) {
			t.Helper()
			require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
		}
		clk := clocktesting.NewFakeClock(time.Now())
		file := newFileMetadata(path, time.Minute, clk)
		defer file.Close()
		write(`{"environment": "staging"}`)
		require.NoError(t, file.Open(context.Background()))

		// A poll reads the file while a writer replaces it: the file is read again after a short delay.
		write(`{"environment": "mainte`)
		clk.Step(time.Minute)
		synctest.Wait()
		write(`{"environment": "maintenance"}`)
		clk.Step(fileRetryDelay)
		synctest.Wait()
		require.Equal(t, map[string]string{"environment": "maintenance"}, file.values())

		// Content that is still invalid when read again has no labels.
		write(`{"environment": 1}`)
		clk.Step(time.Minute)
		synctest.Wait()
		require.Equal(t, map[string]string{"environment": "maintenance"}, file.values())
		clk.Step(fileRetryDelay)
		synctest.Wait()
		require.Empty(t, file.values())

		// Neither has a file larger than the limit.
		write(`{"environment": "maintenance"}`)
		clk.Step(time.Minute)
		synctest.Wait()
		require.NotEmpty(t, file.values())
		write(`{"environment": "` + strings.Repeat("a", maxFileSize) + `"}`)
		clk.Step(time.Minute)
		synctest.Wait()
		clk.Step(fileRetryDelay)
		synctest.Wait()
		require.Empty(t, file.values())

		// Nor has content other than one object of string values, such as a null, while an empty object is valid.
		for _, content := range []string{`null`, `{"environment": "maintenance", "zone": null}`} {
			write(`{}`)
			clk.Step(time.Minute)
			synctest.Wait()
			require.Empty(t, file.err, "an empty object is valid")
			write(content)
			clk.Step(time.Minute)
			synctest.Wait()
			clk.Step(fileRetryDelay)
			synctest.Wait()
			require.Empty(t, file.values(), content)
			require.NotEmpty(t, file.err, content)
		}

		// Nor has a file that is missing when read again, and the error of that read is the one recorded.
		write(`{"environment": "maintenance"}`)
		clk.Step(time.Minute)
		synctest.Wait()
		write(`{"environment": 1}`)
		clk.Step(time.Minute)
		synctest.Wait()
		require.Equal(t, map[string]string{"environment": "maintenance"}, file.values())
		require.NoError(t, os.Remove(path))
		clk.Step(fileRetryDelay)
		synctest.Wait()
		require.Empty(t, file.values())
		require.Contains(t, file.err, path, "a read error names the file, unlike a decoding error")
	})
}

func TestFileMetadataOpenTwice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		file := newFileMetadata(filepath.Join(t.TempDir(), "labels.json"), time.Minute, clocktesting.NewFakeClock(time.Now()))
		defer file.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel() // runs before the deferred Close: the first poller ends with ctx even if a second Open started another
		require.NoError(t, file.Open(ctx))
		require.NoError(t, file.Open(context.Background()), "a second Open does nothing")
	})
}

func TestFileMetadataReopen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "labels.json")
		write := func(content string) {
			t.Helper()
			require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
		}
		file := NewFileMetadata(path, time.Minute) // the real clock, as in TestFileMetadataEmptyAtStartup
		defer file.Close()

		// Opened again after Close, the watcher reads the changed file and polls it, as a new one does.
		write(`{"environment": "maintenance"}`)
		require.NoError(t, file.Open(context.Background()))
		require.NoError(t, file.Close())
		require.NoError(t, file.Close(), "a second Close does nothing")
		write(`{"environment": "production"}`)
		require.NoError(t, file.Open(context.Background()))
		require.Equal(t, map[string]string{"environment": "production"}, file.values())
		require.Equal(t, 1.0, gaugeValue(t, "adxmon_collector_metadata_file_enabled"))
		write(`{"environment": "staging"}`)
		time.Sleep(time.Minute)
		synctest.Wait()
		require.Equal(t, map[string]string{"environment": "staging"}, file.values())

		// Unchanged content is decoded again.
		current := file.labels.Load()
		require.NoError(t, file.Close())
		require.NoError(t, file.Open(context.Background()))
		require.NotSame(t, current, file.labels.Load())
		require.Equal(t, map[string]string{"environment": "staging"}, file.values())

		// Opened again on invalid content, the watcher has none of the labels of the previous open, as a new one has, and
		// unchanged invalid content is warned about again.
		require.NoError(t, file.Close())
		write(`{"environment": 1}`)
		require.NoError(t, file.Open(context.Background()))
		require.Empty(t, file.values(), "as a new watcher has")
		require.NotEmpty(t, file.err)
		require.NoError(t, file.Close())
		require.Empty(t, file.err)
		require.NoError(t, file.Open(context.Background()))
		require.NotEmpty(t, file.err)
		require.Empty(t, file.values())
		require.NoError(t, file.Close())

		// Once the context given to Open is cancelled, Open still does nothing until Close; after Close, an Open with
		// that context, already ended at the call, returns its error, reads nothing and leaves the watcher as it was.
		write(`{"environment": "maintenance"}`)
		ctx, cancel := context.WithCancel(context.Background())
		require.NoError(t, file.Open(ctx))
		cancel()
		synctest.Wait()
		write(`{"environment": "production"}`)
		require.NoError(t, file.Open(context.Background()))
		require.Equal(t, map[string]string{"environment": "maintenance"}, file.values())
		require.NoError(t, file.Close())
		require.ErrorIs(t, file.Open(ctx), context.Canceled)
		require.Equal(t, map[string]string{"environment": "maintenance"}, file.values())
		require.NoError(t, file.Open(context.Background()))
		require.Equal(t, map[string]string{"environment": "production"}, file.values())
	})
}

func TestDecode(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		wantErr string // empty when the content is valid
	}{
		{name: "empty object", content: `{}`},
		{name: "white space around", content: " \n{\"environment\": \"maintenance\", \"zone\": \"west\"}\t\n"},
		{name: "escapes", content: `{"caf\u00e9": "a \"quoted\"\tvalue"}`},
		{name: "empty value", content: `{"environment": ""}`},
		{name: "empty name", content: `{"": "maintenance"}`},
		{name: "names that differ in case", content: `{"Zone": "west", "zone": "east"}`},
		{name: "empty file", content: ``, wantErr: "unexpected end of JSON input"},
		{name: "white space only", content: " \n\t", wantErr: "unexpected end of JSON input"},
		{name: "null", content: `null`, wantErr: "content is not a JSON object"},
		{name: "array", content: `[]`, wantErr: "cannot unmarshal array"},
		{name: "number", content: `1`, wantErr: "cannot unmarshal number"},
		{name: "string", content: `"maintenance"`, wantErr: "cannot unmarshal string"},
		{name: "true", content: `true`, wantErr: "cannot unmarshal bool"},
		{name: "null value", content: `{"environment": null}`, wantErr: `value of "environment" is not a string`},
		{name: "object value", content: `{"environment": {}}`, wantErr: "cannot unmarshal object"},
		{name: "array value", content: `{"environment": []}`, wantErr: "cannot unmarshal array"},
		{name: "number value", content: `{"environment": 1}`, wantErr: "cannot unmarshal number"},
		{name: "true value", content: `{"environment": true}`, wantErr: "cannot unmarshal bool"},
		{name: "false value", content: `{"environment": false}`, wantErr: "cannot unmarshal bool"},
		{name: "repeated name, null first", content: `{"environment": null, "environment": "maintenance"}`, wantErr: `name "environment" occurs more than once`},
		{name: "repeated name, null last", content: `{"environment": "maintenance", "environment": null}`, wantErr: `name "environment" occurs more than once`},
		{name: "repeated name, two strings", content: `{"environment": "maintenance", "environment": "production"}`, wantErr: `name "environment" occurs more than once`},
		{name: "repeated name through an escape", content: `{"environment": "maintenance", "\u0065nvironment": "production"}`, wantErr: `name "environment" occurs more than once`},
		{name: "repeated empty name", content: `{"": "maintenance", "": "production"}`, wantErr: `name "" occurs more than once`},
		{name: "repeated name, number first", content: `{"environment": 1, "environment": "maintenance"}`, wantErr: "cannot unmarshal number"},
		{name: "names that decode to the same replacement character", content: "{\"\xff\": \"maintenance\", \"\xfe\": \"production\"}", wantErr: "content is not valid UTF-8"},
		{name: "value with a byte that is not UTF-8", content: "{\"environment\": \"\xff\"}", wantErr: "content is not valid UTF-8"},
		{name: "name with a byte that is not UTF-8", content: "{\"\xff\": \"maintenance\"}", wantErr: "content is not valid UTF-8"},
		{name: "multi-byte sequence cut short", content: "{\"environment\": \"\xe2\x82\"}", wantErr: "content is not valid UTF-8"},
		{name: "overlong encoding", content: "{\"environment\": \"\xc0\xaf\"}", wantErr: "content is not valid UTF-8"},
		{name: "surrogate encoded as UTF-8", content: "{\"environment\": \"\xed\xa0\x80\"}", wantErr: "content is not valid UTF-8"},
		{name: "byte order mark before the object", content: "\xef\xbb\xbf{\"environment\": \"maintenance\"}", wantErr: "invalid character"},
		{name: "half of a surrogate pair in a value", content: `{"environment": "\ud800"}`, wantErr: `name or value of "environment" holds U+FFFD`},
		{name: "half of a surrogate pair in a name", content: `{"\udc00": "maintenance"}`, wantErr: "name or value of \"\ufffd\" holds U+FFFD"},
		{name: "surrogate pair in the wrong order", content: `{"environment": "\udc00\ud800"}`, wantErr: `name or value of "environment" holds U+FFFD`},
		{name: "surrogate pair", content: `{"environment": "\ud83d\ude00"}`},
		{name: "replacement character", content: "{\"environment\": \"\ufffd\"}", wantErr: `name or value of "environment" holds U+FFFD`},
		{name: "replacement character as an escape", content: `{"environment": "\ufffd"}`, wantErr: `name or value of "environment" holds U+FFFD`},
		{name: "escaped NUL", content: `{"environment": "\u0000"}`},
		{name: "text after the object", content: `{"environment": "maintenance"} x`, wantErr: "after top-level value"},
		{name: "second object after the object", content: `{"environment": "maintenance"} {}`, wantErr: "after top-level value"},
		{name: "missing colon", content: `{"environment" "maintenance"}`, wantErr: "after object key"},
		{name: "trailing comma", content: `{"environment": "maintenance",}`, wantErr: "looking for beginning of object key string"},
		{name: "object not closed", content: `{"environment": "maintenance"`, wantErr: "unexpected end of JSON input"},
		{name: "larger than the limit", content: `{"environment": "` + strings.Repeat("a", maxFileSize) + `"}`, wantErr: "file is larger than 65536 bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			labels, err := decode([]byte(tc.content))
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.Nil(t, labels)
				return
			}
			require.NoError(t, err)
			// Valid content has the labels that json.Unmarshal finds in it.
			var want map[string]string
			require.NoError(t, json.Unmarshal([]byte(tc.content), &want))
			require.Equal(t, want, labels)
		})
	}
}

func TestFileMetadataEmptyAtStartup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "labels.json")
		require.NoError(t, os.WriteFile(path, nil, 0o644))
		// The real clock: time in the bubble moves only while every goroutine waits, so a wait shows as time passed.
		file := NewFileMetadata(path, time.Minute)
		defer file.Close()

		// An empty file is invalid content like any other: Open reads it once, without waiting, and has no labels.
		start := time.Now()
		require.NoError(t, file.Open(context.Background()))
		require.Zero(t, time.Since(start), "Open does not wait")
		require.Empty(t, file.values())
		require.NotEmpty(t, file.err, "the empty file is warned about")
		require.Equal(t, 1.0, gaugeValue(t, "adxmon_collector_metadata_file_enabled"))
		require.Equal(t, 0.0, gaugeValue(t, "adxmon_collector_metadata_file_labels"))

		// A later poll of the same empty file changes nothing.
		current := file.labels.Load()
		time.Sleep(time.Minute + fileRetryDelay)
		require.Same(t, current, file.labels.Load())

		// A valid file written after it is read at the next poll, and not after the delay of a re-read.
		require.NoError(t, os.WriteFile(path, []byte(`{"environment": "maintenance"}`), 0o644))
		time.Sleep(fileRetryDelay)
		require.Empty(t, file.values())
		time.Sleep(time.Minute)
		require.Equal(t, map[string]string{"environment": "maintenance"}, file.values())
	})
}

func TestFileMetadataCloseDuringRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "labels.json")
		require.NoError(t, os.WriteFile(path, []byte(`{"environment": "maintenance"}`), 0o644))
		file := NewFileMetadata(path, time.Minute) // the real clock, as in TestFileMetadataEmptyAtStartup
		defer file.Close()
		require.NoError(t, file.Open(context.Background()))

		// A poll finds invalid content and waits to read it again, the labels still in place; Close ends that wait.
		require.NoError(t, os.WriteFile(path, []byte(`{"environment": 1}`), 0o644))
		time.Sleep(time.Minute + fileRetryDelay/2)
		require.Equal(t, map[string]string{"environment": "maintenance"}, file.values())
		start := time.Now()
		require.NoError(t, file.Close())
		require.Zero(t, time.Since(start), "Close ends the wait")

		// Nothing is read or stored after Close: a valid file, and the time of a re-read and of a poll, change nothing.
		require.NoError(t, os.WriteFile(path, []byte(`{"environment": "production"}`), 0o644))
		time.Sleep(time.Minute)
		require.Equal(t, map[string]string{"environment": "maintenance"}, file.values())
	})
}

func gaugeValue(t *testing.T, name string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() == name {
			return family.GetMetric()[0].GetGauge().GetValue()
		}
	}
	require.FailNow(t, "gauge not registered", name)
	return 0
}
