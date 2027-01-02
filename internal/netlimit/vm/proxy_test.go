package vm

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func status(t *testing.T, socket, request string) int {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", socket)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	_, err = conn.Write([]byte(request))
	require.NoError(t, err)
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	_ = response.Body.Close()
	return response.StatusCode
}

func TestServeRefusesWhatIsNotAllowedAndStopsWithItsMarker(t *testing.T) {
	dir, err := os.MkdirTemp("", "vl") //nolint:usetesting // socket paths are length limited
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	cfg := Config{
		Socket: filepath.Join(dir, "p.sock"), Log: filepath.Join(dir, logFile),
		Marker: filepath.Join(dir, markerFile), Generation: "one",
		Allow: []poolconfig.AllowRule{{Host: "example.com", Ports: []int{443}}},
		Routes: []egress.Route{{
			Name: "openai", Upstream: "https://api.openai.com",
			Header: "Authorization", Value: "key-value",
		}},
	}
	require.NoError(t, os.WriteFile(cfg.Marker, []byte(cfg.Generation), 0o600))
	done := make(chan error, 1)
	go func() { done <- Serve(context.Background(), cfg) }()
	host := Host{Dir: dir, Socket: cfg.Socket}
	require.Eventually(t, func() bool { return host.Running(t.Context()) },
		5*time.Second, 20*time.Millisecond)

	assert.Equal(t, http.StatusForbidden, status(t, cfg.Socket,
		"CONNECT refused.example:443 HTTP/1.1\r\nHost: refused.example:443\r\n\r\n"))
	assert.Equal(t, http.StatusNotFound, status(t, cfg.Socket,
		"GET /unknown/v1 HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n"))

	log, err := host.Log()
	require.NoError(t, err)
	assert.Contains(t, string(log), `"host":"refused.example"`)
	assert.NotContains(t, string(log), "key-value")

	require.NoError(t, host.Stop(t.Context()))
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the proxy did not stop")
	}
}
