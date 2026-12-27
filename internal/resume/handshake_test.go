package resume

import (
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type muteTransport struct {
	*io.PipeReader
	*io.PipeWriter
}

func (t muteTransport) Close() error {
	_ = t.PipeReader.Close()
	return t.PipeWriter.Close()
}

func TestAttachGivesUpOnAPeerThatNeverAnswers(t *testing.T) {
	reader, _ := io.Pipe()
	_, writer := io.Pipe()
	stream := NewStream(Options{SilenceLimit: 100 * time.Millisecond})
	attached := make(chan error, 1)

	go func() { attached <- stream.Attach(muteTransport{PipeReader: reader, PipeWriter: writer}) }()

	select {
	case err := <-attached:
		require.ErrorIs(t, err, ErrTransportLost)
	case <-time.After(5 * time.Second):
		t.Fatal("attach is stuck in the handshake")
	}
}
