package resume

import (
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFailIfDetachedSparesAnAttachedStream(t *testing.T) {
	stream := NewStream(Options{})
	a, b := net.Pipe()
	defer func() { _ = b.Close() }()
	attached := make(chan error, 1)
	go func() { attached <- stream.Attach(a) }()
	require.Eventually(
		t,
		func() bool { return stream.DetachedFor() == 0 },
		time.Second,
		time.Millisecond,
	)
	called := false

	assert.False(t, stream.FailIfDetached(errors.New("evicted"), func() { called = true }))
	assert.False(t, called)
	assert.False(t, stream.Finished())

	_ = b.Close()
	require.Error(t, <-attached)
}

func TestFailIfDetachedRefusesLaterAttaches(t *testing.T) {
	stream := NewStream(Options{})

	require.True(t, stream.FailIfDetached(errors.New("evicted"), func() {}))

	a, b := net.Pipe()
	defer func() { _ = b.Close() }()
	require.ErrorIs(t, stream.Attach(a), ErrClosed)
}
