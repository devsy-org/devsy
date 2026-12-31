package docker

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

func TestFindDevContainerLifecycleIdentity(t *testing.T) {
	const osWindows = "windows"
	const savedID = "recorded"
	if runtime.GOOS == osWindows {
		t.Skip("uses a POSIX Docker CLI fixture")
	}
	binary := filepath.Join(t.TempDir(), "docker-fake")
	script := `#!/bin/sh
if [ "$*" = 'ps -aq --no-trunc --filter id=recorded' ]; then
  case "$INSPECT_RESULT" in
    gone) exit 0 ;;
    present) echo recorded; exit 0 ;;
  esac
  exit 1
fi
case "$INSPECT_RESULT" in gone|present) exit 1 ;; esac
[ "$1" = inspect ] && [ "$4" = recorded ] && [ -n "$INSPECT_RESULT" ] || exit 1
printf '[{"Id":"%s","State":{"Status":"exited"},"Config":{"Labels":%s}}]' "$INSPECT_RESULT" "$INSPECT_LABELS"
`
	require.NoError(t, os.WriteFile(binary, []byte(script), 0o600))
	// #nosec G302 -- only the test owner can execute this temporary fake engine.
	require.NoError(t, os.Chmod(binary, 0o700))
	driver, err := NewDockerDriver(&provider.AgentWorkspaceInfo{
		Workspace: &provider.Workspace{},
		Agent: provider.ProviderAgentConfig{
			Docker: provider.ProviderDockerDriverConfig{Path: binary, Runtime: testDockerCmd},
		},
		ExecIDLabels:         []string{"group=a=b", "empty="},
		LifecycleContainerID: savedID,
	})
	require.NoError(t, err)
	const matching = `{"group":"a=b","empty":""}`
	for _, tc := range []struct {
		name, id, labels string
		valid            bool
	}{
		{"stopped", savedID, matching, true},
		{"another container", "other", matching, false},
		{"missing empty label", savedID, `{"group":"a=b"}`, false},
		{"wrong label", savedID, `{"group":"a","empty":""}`, false},
		{"inspect failure", "", "", false},
		{"inspect failed but still listed", "present", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("INSPECT_RESULT", tc.id)
			t.Setenv("INSPECT_LABELS", tc.labels)
			details, err := driver.FindDevContainer(t.Context(), "workspace-id")
			if !tc.valid {
				require.Error(t, err)
				require.Nil(t, details)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, details)
			require.Equal(t, tc.id, details.ID)
			require.Equal(t, config.ContainerStatusExited, details.State.Status)
		})
	}
	t.Setenv("INSPECT_RESULT", "gone")
	details, err := driver.FindDevContainer(t.Context(), "workspace-id")
	require.NoError(t, err)
	require.Nil(t, details)
}
