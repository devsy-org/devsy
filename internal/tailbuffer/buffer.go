package tailbuffer

import "fmt"

type Buffer struct {
	cap     int
	buf     []byte
	written int64
}

func New(capacity int) *Buffer {
	if capacity < 64 {
		capacity = 64
	}
	return &Buffer{cap: capacity, buf: make([]byte, 0, capacity)}
}

func (b *Buffer) Write(p []byte) (int, error) {
	n := len(p)
	b.written += int64(n)
	if len(p) >= b.cap {
		b.buf = append(b.buf[:0], p[len(p)-b.cap:]...)
		return n, nil
	}
	if len(b.buf)+len(p) > b.cap {
		drop := len(b.buf) + len(p) - b.cap
		b.buf = b.buf[drop:]
	}
	b.buf = append(b.buf, p...)
	return n, nil
}
func (b *Buffer) Truncated() bool     { return b.written > int64(b.cap) }
func (b *Buffer) BytesWritten() int64 { return b.written }
func (b *Buffer) String() string {
	if !b.Truncated() {
		return string(b.buf)
	}
	return fmt.Sprintf("... [%d bytes dropped] ...\n%s", b.written-int64(len(b.buf)), b.buf)
}
