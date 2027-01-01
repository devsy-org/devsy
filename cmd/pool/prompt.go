package pool

import (
	"errors"
	"io"
	"os"
)

const (
	stdinPrompt    = "-"
	maxStdinPrompt = 1 << 20
)

func spoolPrompt(in io.Reader) (path string, remove func(), err error) {
	data, err := io.ReadAll(io.LimitReader(in, maxStdinPrompt+1))
	if err != nil {
		return "", nil, err
	}
	if len(data) > maxStdinPrompt {
		return "", nil, errors.New("the prompt on stdin must be at most 1 MiB")
	}
	file, err := os.CreateTemp("", "devsy-prompt-*")
	if err != nil {
		return "", nil, err
	}
	remove = func() { _ = os.Remove(file.Name()) }
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		remove()
		return "", nil, err
	}
	return file.Name(), remove, nil
}
