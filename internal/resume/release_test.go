package resume

import (
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAttachReturnsWhenTheStreamFailsWithAFullReceiveBuffer(t *testing.T) {
	sender := NewStream(Options{})
	receiver := NewStream(Options{ReceiveBuffer: 1})
	a, b := net.Pipe()
	attached := make(chan error, 1)
	go func() { _ = sender.Attach(a) }()
	go func() { attached <- receiver.Attach(b) }()
	go func() { _, _ = sender.Write(make([]byte, 3*maxFrameData)) }()
	require.Eventually(t, func() bool {
		receiver.mu.Lock()
		defer receiver.mu.Unlock()
		return len(receiver.in) > 0
	}, time.Second, time.Millisecond)

	receiver.Fail(errors.New("abandoned"))

	select {
	case err := <-attached:
		require.Error(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("attach is stuck behind the full receive buffer")
	}
}

func TestOnlyACompletedHandshakeCountsAsAResume(t *testing.T) {
	stream := NewStream(Options{SilenceLimit: 100 * time.Millisecond})
	a, b := net.Pipe()
	defer func() { _ = b.Close() }()

	require.Error(t, stream.Attach(a))

	assert.Zero(t, stream.Resumes())
}

func TestASupersededHandshakeLeavesTheStreamAlone(t *testing.T) {
	stream := NewStream(Options{})
	stream.generation = 2

	_, err := stream.resumeFrom(1, 99)

	require.ErrorIs(t, err, ErrTransportLost)
	assert.NoError(t, stream.failed)
}
