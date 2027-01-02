package relay_test

import (
	"bufio"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress/relay"
	"github.com/stretchr/testify/require"
)

func TestBridgeCarriesASenderToTheHubAndBack(t *testing.T) {
	dir, err := os.MkdirTemp("", "relay") //nolint:usetesting // socket paths must stay short
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	hubPath, proxyPath := filepath.Join(dir, "hub"), filepath.Join(dir, "proxy")
	hub, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", hubPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = hub.Close() })
	go echoLines(hub)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		relay.Bridge(ctx, hubPath, func(ctx context.Context, in io.Reader, out io.Writer) error {
			return relay.Serve(ctx, proxyPath, in, out)
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	for _, message := range []string{"first\n", "after reconnect\n"} {
		require.Equal(t, message, roundTrip(t, proxyPath, message))
	}
}

func roundTrip(t *testing.T, path, message string) string {
	t.Helper()
	var reply string
	require.Eventually(t, func() bool {
		var err error
		reply, err = send(t.Context(), path, message)
		return err == nil
	}, 5*time.Second, 20*time.Millisecond)
	return reply
}

func send(ctx context.Context, path, message string) (string, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		return "", err
	}
	if _, err := io.WriteString(conn, message); err != nil {
		return "", err
	}
	return bufio.NewReader(conn).ReadString('\n')
}

func echoLines(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { _ = conn.Close() }()
			_, _ = io.Copy(conn, conn)
		}()
	}
}
