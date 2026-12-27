//go:build linux || darwin

package daemon

import (
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func readPrompt(path string) ([]byte, error) {
	if !filepath.IsAbs(path) {
		return nil, errPrompt
	}
	fd, err := unix.Open(
		path,
		unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NOCTTY,
		0,
	)
	if err != nil {
		return nil, errPrompt
	}
	file := os.NewFile(uintptr(fd), "prompt")
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if !validPromptFile(info, err) {
		return nil, errPrompt
	}
	return readPromptBytes(file)
}

func validPromptFile(info os.FileInfo, err error) bool {
	return err == nil && info.Mode().IsRegular() && info.Size() <= maxPromptBytes
}

func readPromptBytes(src io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(src, maxPromptBytes+1))
	if err != nil || len(data) > maxPromptBytes {
		return nil, errPrompt
	}
	return data, nil
}
