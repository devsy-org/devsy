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
	"time"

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
	t.Setenv(config.EnvWorkspaceAgentBinary, "")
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

func TestWorkspaceBinaryOverrideDoesNotReplaceMachineCLI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(config.EnvHome, dir)
	full := filepath.Join(dir, "machine")
	slim := filepath.Join(dir, "helper")
	require.NoError(t, os.WriteFile(full, []byte("full cli"), 0o600))
	require.NoError(t, os.WriteFile(slim, []byte("slim helper"), 0o600))
	t.Setenv(config.EnvAgentBinary, "")
	t.Setenv(config.EnvWorkspaceAgentBinary, slim)
	machine, err := NewBinaryManager("")
	require.NoError(t, err)
	workspace, err := NewWorkspaceAgentBinaryManager("")
	require.NoError(t, err)
	require.False(t, machine.HasLocalOverride(foreignArch()))
	require.True(t, workspace.HasLocalOverride(foreignArch()))
	read := func(manager *BinaryManager) string {
		binary, err := manager.AcquireBinary(t.Context(), foreignArch())
		require.NoError(t, err)
		defer func() { _ = binary.Close() }()
		data, err := io.ReadAll(binary)
		require.NoError(t, err)
		return string(data)
	}
	require.Equal(t, "slim helper", read(workspace))
	t.Setenv(config.EnvAgentBinary, full)
	require.Equal(t, "full cli", read(machine))
	require.Equal(t, "slim helper", read(workspace))
	t.Setenv(config.EnvWorkspaceAgentBinary, " ")
	require.Equal(t, "full cli", read(workspace))
}

func TestWorkspaceBinaryOverridePrefersLocalTransferOnlyForWorkspace(t *testing.T) {
	t.Setenv(config.EnvWorkspaceAgentBinary, "helper")
	workspace := InjectOptions{WorkspaceAgent: true, PreferDownloadFromRemoteUrl: new(true)}
	workspace.ApplyDefaults()
	require.False(t, *workspace.PreferDownloadFromRemoteUrl)
	require.True(t, workspace.SkipVersionCheck)
	machine := InjectOptions{PreferDownloadFromRemoteUrl: new(true)}
	machine.ApplyDefaults()
	require.True(t, *machine.PreferDownloadFromRemoteUrl)
}

func TestWorkspaceAgentBinaryPrefersTheAgent(t *testing.T) {
	agentAsset := config.WorkspaceAgentFileName(foreignArch())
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
		os.WriteFile(filepath.Join(dir, "devsy-agent-linux-arm64.bin"), []byte("a"), 0o600),
	)
	source := &SiblingSource{Dir: dir}

	binary, err := source.GetBinary(t.Context(), "arm64")
	require.NoError(t, err)
	require.NoError(t, binary.Close())

	_, err = source.GetBinary(t.Context(), "amd64")
	require.ErrorIs(t, err, os.ErrNotExist)
}

func offlineBinary(t *testing.T, handler http.HandlerFunc) []byte {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	t.Setenv(config.EnvHome, t.TempDir())
	t.Setenv(config.EnvAgentBinary, "")
	t.Setenv(config.EnvWorkspaceAgentBinary, "")
	t.Setenv(config.EnvAgentURL, server.URL)

	manager, err := NewWorkspaceAgentBinaryManager(server.URL)
	require.NoError(t, err)
	binary, err := manager.AcquireBinary(t.Context(), runtime.GOARCH)
	require.NoError(t, err)
	defer func() { _ = binary.Close() }()
	head := make([]byte, 4)
	_, err = io.ReadFull(binary, head)
	require.NoError(t, err)
	return head
}

func TestWorkspaceAgentFallsBackToItsOwnProgramWhenTheDownloadIsCutOff(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only a Linux host can supply its own program")
	}

	head := offlineBinary(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = io.WriteString(w, "partial")
	})

	assert.Equal(t, "\x7fELF", string(head))
}

func TestWorkspaceAgentFallsBackWhenTheServerNeverAnswers(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only a Linux host can supply its own program")
	}
	previous := optionalDownloadResponseTimeout
	optionalDownloadResponseTimeout = 100 * time.Millisecond
	t.Cleanup(func() { optionalDownloadResponseTimeout = previous })

	head := offlineBinary(t, func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})

	assert.Equal(t, "\x7fELF", string(head))
}
