//go:build linux || darwin

package daemon

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestPromptFile(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, root.Close()) })
	require.NoError(t, root.WriteFile("prompt", []byte("input"), 0o600))
	require.NoError(t, root.WriteFile("large", make([]byte, maxPromptBytes+1), 0o600))
	require.NoError(t, root.Symlink("prompt", "link"))
	dir, err := os.Getwd()
	require.NoError(t, err)
	relative, err := filepath.Rel(dir, filepath.Join(root.Name(), "prompt"))
	require.NoError(t, err)
	for name, path := range map[string]string{
		"relative": relative, "directory": root.Name(), "device": "/dev/null",
		"tty":       "/dev/tty",
		missingName: filepath.Join(root.Name(), missingName), "symlink": filepath.Join(root.Name(), "link"),
		"too large": filepath.Join(root.Name(), "large"),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := readPrompt(path)
			require.ErrorIs(t, err, errPrompt)
		})
	}
	input := fmt.Sprintf(
		"{\"v\":1,\"op\":\"run\",\"prompt_file\":%q}\n",
		filepath.Join(root.Name(), "prompt"),
	)
	req, err := parseRequest(input)
	require.NoError(t, err)
	stdin, err := loadPrompt(req.PromptFile)
	require.NoError(t, err)
	require.Equal(t, "input", string(stdin))
}

func TestPromptFIFORejectsWithoutBlocking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fifo")
	require.NoError(t, unix.Mkfifo(path, 0o600))
	done := make(chan error, 1)
	go func() {
		_, err := readPrompt(path)
		done <- err
	}()
	select {
	case err := <-done:
		require.ErrorIs(t, err, errPrompt)
	case <-time.After(testWait):
		fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK, 0)
		if err == nil {
			_ = unix.Close(fd)
		}
		t.Fatal("opening the FIFO blocked")
	}
}

func TestPromptDescriptorChecks(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, root.Close()) })
	require.NoError(t, root.WriteFile("large", make([]byte, maxPromptBytes+1), 0o600))
	info, err := root.Stat("large")
	require.NoError(t, err)
	require.False(t, validPromptFile(info, nil))
	require.False(t, validPromptFile(nil, os.ErrPermission))
	info, err = root.Stat(".")
	require.NoError(t, err)
	require.False(t, validPromptFile(info, nil))
}

func TestPromptReadCapAndError(t *testing.T) {
	src := strings.NewReader(strings.Repeat("x", maxPromptBytes+2))
	_, err := readPromptBytes(src)
	require.ErrorIs(t, err, errPrompt)
	require.Equal(t, 1, src.Len())
	_, err = readPromptBytes(iotest.ErrReader(os.ErrPermission))
	require.ErrorIs(t, err, errPrompt)
}

func TestPromptAcceptsExactlyTheSizeLimit(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, root.Close()) })
	require.NoError(t, root.WriteFile("exact", make([]byte, maxPromptBytes), 0o600))
	info, err := root.Stat("exact")
	require.NoError(t, err)
	require.True(t, validPromptFile(info, nil))
	data, err := readPromptBytes(bytes.NewReader(make([]byte, maxPromptBytes)))
	require.NoError(t, err)
	require.Len(t, data, maxPromptBytes)
}
