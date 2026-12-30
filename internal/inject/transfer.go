package inject

import (
	"context"
	"fmt"
	"io"
	"time"
)

type transferWriter struct {
	pipe    io.Writer
	idle    *time.Timer
	timeout time.Duration
}

func (w transferWriter) Write(data []byte) (int, error) {
	n, err := w.pipe.Write(data)
	if n > 0 {
		w.idle.Reset(w.timeout)
	}
	return n, err
}

func (s *session) transfer(ctx context.Context, size int64, payload io.Reader) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	interrupt := context.AfterFunc(ctx, func() { _ = s.stdin.w.Close() })
	defer interrupt()
	idle := time.AfterFunc(s.opts.Timeout, func() { cancel(context.DeadlineExceeded) })
	defer idle.Stop()
	writer := transferWriter{pipe: s.stdin.w, idle: idle, timeout: s.opts.Timeout}
	err := writer.send(size, payload)
	if cause := context.Cause(ctx); cause != nil {
		return fmt.Errorf("transfer agent binary: %w", cause)
	}
	return err
}

func (w transferWriter) send(size int64, payload io.Reader) error {
	if _, err := fmt.Fprintf(w, "%d\n", size); err != nil {
		return fmt.Errorf("write binary size: %w", err)
	}
	var chunk [4096]byte
	written, err := io.CopyBuffer(w, io.LimitReader(payload, size), chunk[:])
	if err != nil {
		return fmt.Errorf("write binary payload: %w", err)
	}
	if written != size {
		return fmt.Errorf("write binary payload: %w", io.ErrUnexpectedEOF)
	}
	return nil
}
