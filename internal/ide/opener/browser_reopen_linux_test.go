package opener

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/tunnel"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestReusedBrowserTunnelOpensRecordedURLBeforeReturning(t *testing.T) {
	setupTempHome(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	binDir := t.TempDir()
	openedURL := filepath.Join(binDir, "opened-url")
	t.Setenv("PATH", binDir)
	t.Setenv("APPIMAGE", "")
	t.Setenv("DEVSY_TEST_OPENED_URL", openedURL)
	root, err := os.OpenRoot(binDir)
	require.NoError(t, err)
	defer func() { _ = root.Close() }()
	require.NoError(t, root.WriteFile(
		"xdg-open", []byte("#!/bin/sh\nprintf '%s' \"$1\" > \"$DEVSY_TEST_OPENED_URL\"\n"), 0o600,
	))
	require.NoError(t, root.Chmod("xdg-open", 0o700))

	created, err := helperCreateTime(os.Getpid())
	require.NoError(t, err)
	existing := TunnelState{
		PID: os.Getpid(), CreateTime: created, TargetURL: server.URL, PreparationVersion: 1,
	}
	require.NoError(t, WriteTunnelState("ctx", "ws", existing))
	marker, err := browserPreparation("ctx", "ws", &existing)
	require.NoError(t, err)
	require.NoError(t, marker.Mark())
	t.Cleanup(marker.Close)

	_, err = startDetachedBrowserTunnel(t.Context(), IDEParams{
		Client: preparationClient{}, DevsyConfig: &config.Config{},
	}, tunnel.BrowserTunnelParams{}, browserIDEInvocation{OpenBrowser: true})
	require.NoError(t, err)

	contents, err := root.ReadFile("opened-url")
	require.NoError(t, err, "the browser must be launched before the CLI can exit")
	require.Equal(t, server.URL, string(contents))
}
