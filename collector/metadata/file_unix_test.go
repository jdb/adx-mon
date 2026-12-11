//go:build unix

package metadata

import (
	"context"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	clocktesting "k8s.io/utils/clock/testing"
)

func TestFileMetadataFIFO(t *testing.T) {
	// A FIFO with no writer would block a plain open: it is not a regular file, so it has no labels.
	path := filepath.Join(t.TempDir(), "labels.json")
	require.NoError(t, syscall.Mkfifo(path, 0o644))
	file := newFileMetadata(path, time.Minute, clocktesting.NewFakeClock(time.Now()))
	defer file.Close()
	require.NoError(t, file.Open(context.Background()))
	require.Empty(t, file.values())
	require.NotEmpty(t, file.err)
}
