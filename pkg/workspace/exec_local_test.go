package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

const fixtureContainerID = "1111111111111111111111111111111111111111111111111111111111111111"

func TestExecOneShotLocalCustomLabels(t *testing.T) {
	if runtime.GOOS == execTestWindowsOS {
		t.Skip("uses a POSIX Docker CLI fixture")
	}
	isolateByUIDHome(t)
	ws := saveExecWorkspace(t, "", []string{"exec-project=shared", "exec-owner=recorded"})
	for _, tc := range []struct {
		name        string
		labels      []string
		inspectMode string
		wantErr     string
	}{
		{name: "stored identity alone"},
		{name: "matching caller label", labels: []string{"exec-color=blue"}},
		{name: "different caller label", labels: []string{"exec-color=red"}, wantErr: "exec-color"},
		{name: "conflicting identity", labels: []string{"exec-project=other"}, wantErr: "exec-project"},
		{name: "absent empty label", labels: []string{"exec-absent="}, wantErr: "exec-absent"},
		{name: "different container ID", inspectMode: "wrong-id", wantErr: "saved container ID"},
		{name: "wrong stored label", inspectMode: "wrong-label", wantErr: "exec-owner"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DEVSY_TEST_EXEC_INSPECT", tc.inspectMode)
			var stdout bytes.Buffer
			res, err := ExecOneShot(t.Context(), ExecOneShotOptions{
				WorkspaceName: ws.ID,
				Provider:      ws.Provider.Name,
				Command:       []string{"exec-fixture"},
				IDLabels:      tc.labels,
				Stdout:        &stdout,
			})
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.Nil(t, res)
				require.Empty(t, stdout.String())
				return
			}
			require.NoError(t, err)
			require.Zero(t, res.ExitCode)
			require.Equal(t, fixtureContainerID, stdout.String())
		})
	}
}

func TestExecOneShotLocalAttachment(t *testing.T) {
	if runtime.GOOS == execTestWindowsOS {
		t.Skip("uses a POSIX Docker CLI fixture")
	}
	isolateByUIDHome(t)
	ws := saveExecWorkspace(t, fixtureContainerID, nil)
	var stdout bytes.Buffer
	opts := ExecOneShotOptions{
		WorkspaceName: ws.ID,
		Provider:      ws.Provider.Name,
		Command:       []string{"exec-fixture"},
		Stdout:        &stdout,
	}
	result, err := ExecOneShot(t.Context(), opts)
	require.NoError(t, err)
	require.Zero(t, result.ExitCode)
	require.Equal(t, fixtureContainerID, stdout.String())

	stdout.Reset()
	require.NoError(t, provider.SaveWorkspaceResult(ws, &devcconfig.Result{}))
	_, err = ExecOneShot(t.Context(), opts)
	require.ErrorContains(t, err, "no saved container result")
	require.Empty(t, stdout.String())
}

func saveExecWorkspace(t *testing.T, source string, labels []string) *provider.Workspace {
	t.Helper()
	const providerName = "exec-local-fixture"
	ws := &provider.Workspace{
		ID:       "labelled-workspace",
		UID:      "labelled-workspace-uid",
		Context:  config.DefaultContext,
		Provider: provider.WorkspaceProviderConfig{Name: providerName},
		Source:   provider.WorkspaceSource{Container: source},
	}
	pc := &provider.ProviderConfig{Name: providerName}
	// Built-in Docker leaves the driver empty.
	pc.Agent.Local = config.BoolTrue
	pc.Exec.Command = []string{"sh", "-c", "${COMMAND}"}
	pc.Agent.Docker.Path = customExecDockerCLI(t)
	require.NoError(t, provider.SaveProviderConfig(ws.Context, pc))
	saveWorkspace(t, ws)
	require.NoError(t, provider.SaveWorkspaceResult(ws, &devcconfig.Result{
		ContainerDetails: &devcconfig.ContainerDetails{ID: fixtureContainerID},
		MergedConfig: &devcconfig.MergedDevContainerConfig{
			UserEnvProbe: string(devcconfig.NoneProbe),
		},
	}))
	dir, err := provider.GetWorkspaceAgentDir(ws.Context, ws.ID)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	// Save through the real agent path, which drops CLIOptions.
	require.NoError(t, agent.PersistAgentWorkspaceInfo(&provider.AgentWorkspaceInfo{
		Origin:     dir,
		Workspace:  ws,
		Agent:      pc.Agent,
		CLIOptions: provider.CLIOptions{IDLabels: labels},
	}))
	return ws
}

func customExecDockerCLI(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "docker-fixture")
	script := `#!/bin/sh
case "$1" in
  ps)
    case "$*" in
      *dev.containers.id=*) exit 0 ;;
    esac
    printf 'other-container\n%s\n' '` + fixtureContainerID + `'
    ;;
  inspect)
    [ "$#" -eq 4 ] && [ "$4" = '` + fixtureContainerID + `' ] || exit 1
    id="$4"
    owner=recorded
    case "$DEVSY_TEST_EXEC_INSPECT" in
      wrong-id) id=other-container ;;
      wrong-label) owner=unmatched ;;
    esac
    printf '[{"Id":"%s","State":{"Status":"running"},"Config":{"Labels":%s}}]' "$id" \
      '{"exec-project":"shared","exec-owner":"'"$owner"'","exec-color":"blue"}'
    ;;
  exec)
    while [ "$#" -gt 2 ]; do shift; done
    [ "$1" = '` + fixtureContainerID + `' ] && [ "$2" = exec-fixture ] || exit 1
    printf '%s' "$1"
    ;;
  *) exit 1 ;;
esac
`
	require.NoError(t, os.WriteFile(binary, []byte(script), 0o600))
	// #nosec G302 -- The CLI fixture must be executable inside t.TempDir.
	require.NoError(t, os.Chmod(binary, 0o700))
	return binary
}
