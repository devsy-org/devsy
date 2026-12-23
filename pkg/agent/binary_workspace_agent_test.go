package agent

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func foreignArch() string {
	if runtime.GOARCH == "arm64" {
		return "amd64"
	}
	return "arm64"
}

func acquireFromMirror(t *testing.T, published ...string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := path.Base(r.URL.Path)
		for _, asset := range published {
			if name == asset {
				_, _ = io.WriteString(w, asset)
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	t.Setenv(config.EnvHome, t.TempDir())
	t.Setenv(config.EnvAgentBinary, "")
	t.Setenv(config.EnvAgentURL, server.URL)

	manager, err := NewWorkspaceAgentBinaryManager(server.URL)
	require.NoError(t, err)
	binary, err := manager.AcquireBinary(t.Context(), foreignArch())
	require.NoError(t, err)
	defer func() { _ = binary.Close() }()
	data, err := io.ReadAll(binary)
	require.NoError(t, err)
	return string(data)
}

func TestWorkspaceAgentBinaryPrefersTheAgent(t *testing.T) {
	agentAsset := "devsy-agent-linux-" + foreignArch()
	fullAsset := "devsy-linux-" + foreignArch()

	assert.Equal(t, agentAsset, acquireFromMirror(t, agentAsset, fullAsset))
}

func TestWorkspaceAgentBinaryFallsBackToTheFullBinary(t *testing.T) {
	fullAsset := "devsy-linux-" + foreignArch()

	assert.Equal(t, fullAsset, acquireFromMirror(t, fullAsset))
}

func TestWorkspaceAgentIsNotDownloadedForDevelopmentBuilds(t *testing.T) {
	t.Setenv(config.EnvAgentURL, "")

	urls, err := WorkspaceAgentDownloadURLs(config.DefaultAgentDownloadURL(), "amd64")

	require.NoError(t, err)
	require.Len(t, urls, 1)
	assert.Equal(t, "devsy-linux-amd64", path.Base(urls[0]))
}

func TestSiblingSourceReadsTheAgentForTheRequestedArch(t *testing.T) {
	dir := t.TempDir()
	require.NoError(
		t,
		os.WriteFile(filepath.Join(dir, "devsy-agent-linux-arm64"), []byte("a"), 0o600),
	)
	source := &SiblingSource{Dir: dir}

	binary, err := source.GetBinary(t.Context(), "arm64")
	require.NoError(t, err)
	require.NoError(t, binary.Close())

	_, err = source.GetBinary(t.Context(), "amd64")
	require.ErrorIs(t, err, os.ErrNotExist)
}
