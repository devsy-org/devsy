package pool

import (
	"context"
	"errors"
	"io"
	"os"
)

const (
	stdinPrompt    = "-"
	maxStdinPrompt = 1 << 20
)

func readPrompt(ctx context.Context, in io.Reader) ([]byte, error) {
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, err := io.ReadAll(io.LimitReader(in, maxStdinPrompt+1))
		done <- result{data, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case read := <-done:
		return read.data, read.err
	}
}

func spoolPrompt(ctx context.Context, in io.Reader) (path string, remove func(), err error) {
	data, err := readPrompt(ctx, in)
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
