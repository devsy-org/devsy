//go:build linux || darwin

package daemon

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

type trackedSocket struct {
	net.Conn
	read, closed bool
	deadline     time.Time
	write        time.Time
}

func (c *trackedSocket) Close() error { c.closed = true; return nil }
func (c *trackedSocket) SetWriteDeadline(at time.Time) error {
	c.write = at
	return nil
}

func (c *trackedSocket) SetReadDeadline(at time.Time) error {
	c.deadline = at
	return nil
}
func (c *trackedSocket) Read([]byte) (int, error) { c.read = true; return 0, io.EOF }
func (c *trackedSocket) Write(b []byte) (int, error) {
	return len(b), nil
}

func TestSocketPeerRefusedBeforeRead(t *testing.T) {
	for _, credErr := range []error{nil, errors.New("unavailable")} {
		conn := new(trackedSocket)
		api := socketAPI{peerUID: func(net.Conn) (int64, error) {
			if credErr != nil {
				return int64(os.Geteuid()), credErr
			}
			return int64(os.Geteuid()) + 1, nil
		}}
		api.handle(t.Context(), conn, nil)
		require.True(t, conn.closed)
		require.False(t, conn.read)
	}
}

func TestSocketRequestDeadline(t *testing.T) {
	conn := new(trackedSocket)
	api := socketAPI{peerUID: func(net.Conn) (int64, error) { return int64(os.Geteuid()), nil }}
	before := time.Now()
	api.handle(t.Context(), conn, nil)
	require.True(t, conn.read)
	require.False(t, conn.deadline.Before(before.Add(10*time.Second)))
	require.False(t, conn.deadline.After(time.Now().Add(10*time.Second)))
	require.False(t, conn.write.Before(before.Add(5*time.Second)))
	require.False(t, conn.write.After(time.Now().Add(5*time.Second)))
}

func TestSocketRequestTimeoutStillWritesError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		api := socketAPI{peerUID: func(net.Conn) (int64, error) { return int64(os.Geteuid()), nil }}
		go api.handle(t.Context(), conn, nil)
		start := time.Now()
		_, err := io.WriteString(peer, "{")
		require.NoError(t, err)
		f := nextFrame(t, json.NewDecoder(peer))
		require.Equal(t, "invalid_request", f.Code)
		require.Equal(t, 10*time.Second, time.Since(start))
	})
}

type panicReadSocket struct{ net.Conn }

func (panicReadSocket) Read([]byte) (int, error) { panic("private socket panic value") }

func TestSocketHandlerRecoversWithoutPanicDetails(t *testing.T) {
	conn, peer := net.Pipe()
	defer func() { _ = peer.Close() }()
	api := socketAPI{peerUID: func(net.Conn) (int64, error) { return int64(os.Geteuid()), nil }}
	go api.handle(t.Context(), panicReadSocket{conn}, nil)
	require.NoError(t, peer.SetDeadline(time.Now().Add(testWait)))
	require.Equal(t, internalFrame(), nextFrame(t, json.NewDecoder(peer)))
}

func nextFrame(t *testing.T, dec *json.Decoder) frame {
	t.Helper()
	var f frame
	require.NoError(t, dec.Decode(&f))
	return f
}
