package gateway

import (
	"errors"
	"io"
	"sync"

	"golang.org/x/crypto/ssh"
)

const copyBufferSize = 32 << 10

// channelOpener opens channels on the final per-user client.
type channelOpener interface {
	OpenChannel(name string, data []byte) (ssh.Channel, <-chan *ssh.Request, error)
}

var bufferPool = sync.Pool{
	New: func() any {
		buf := make([]byte, copyBufferSize)

		return &buf
	},
}

// copyBounded copies with one pooled buffer. Data is never logged or parsed,
// and SSH window accounting provides the backpressure.
func copyBounded(dst io.Writer, src io.Reader) error {
	bufp, ok := bufferPool.Get().(*[]byte)
	if !ok {
		buf := make([]byte, copyBufferSize)
		bufp = &buf
	}
	defer bufferPool.Put(bufp)
	_, err := io.CopyBuffer(struct{ io.Writer }{dst}, struct{ io.Reader }{src}, *bufp)

	return err
}

// halfCloser is a channel whose write side can be closed alone.
type halfCloser interface {
	io.Writer
	CloseWrite() error
}

// copyThenCloseWrite copies src to dst and half-closes dst, preserving EOF.
func copyThenCloseWrite(dst halfCloser, src io.Reader) error {
	err := copyBounded(dst, src)
	_ = dst.CloseWrite()

	return err
}

// rejectOpen turns a backend open failure into the matching rejection.
func rejectOpen(nc ssh.NewChannel, err error) {
	if openErr, ok := errors.AsType[*ssh.OpenChannelError](err); ok {
		_ = nc.Reject(openErr.Reason, "backend refused the channel")

		return
	}
	_ = nc.Reject(ssh.ConnectionFailed, "backend unavailable")
}
