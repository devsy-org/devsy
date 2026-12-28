package agent

import (
	"bytes"
	"context"
	"io"
)

const tailWindow = 256 << 10

type lineTail struct {
	lines   int
	data    []byte
	written int64
	dropped bool
}

func (t *lineTail) Write(p []byte) (int, error) {
	t.written += int64(len(p))
	t.data = append(t.data, p...)
	end := len(bytes.TrimSuffix(t.data, []byte("\n")))
	for range t.lines {
		end = bytes.LastIndexByte(t.data[:end], '\n')
		if end < 0 {
			return len(p), nil
		}
	}
	t.data = t.data[end+1:]
	t.dropped = true
	return len(p), nil
}

func (c *client) tail(
	ctx context.Context,
	target [2]string,
	options logsOptions,
	out io.Writer,
) (*follower, error) {
	for window := int64(tailWindow); ; window *= 4 {
		recent := &lineTail{lines: options.tail}
		f := c.follower(target, recent, false)
		f.offset, f.retry = -window, options.follow
		if _, err := f.run(ctx); err != nil {
			return nil, err
		}
		if !recent.dropped && recent.written < f.offset {
			target[1] = f.name
			continue
		}
		_, err := out.Write(recent.data)
		return f, err
	}
}
