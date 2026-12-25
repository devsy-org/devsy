//go:build !windows

package devcontainer

import (
	"os"
	"path/filepath"
	"testing"

	composetypes "github.com/compose-spec/compose-go/v2/types"
	"github.com/devsy-org/devsy/internal/compose"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

// composeRequireExistingFixture fakes `docker ps` and `docker inspect`. Any
// other command, such as a compose up, exits non-zero so a creation attempt
// cannot pass unnoticed.
func composeRequireExistingFixture(
	t *testing.T,
	status config.ContainerStatus,
) *compose.ComposeHelper {
	t.Helper()
	listed := "fixture-container"
	if status == "" {
		listed = ""
	}
	script := `#!/bin/sh
case " $* " in
  *" ps "*) echo ` + listed + ` ;;
  *" inspect "*) echo '[{"ID":"fixture-container","State":{"Status":"` + string(status) + `"},"Config":{}}]' ;;
  *) exit 48 ;;
esac
`
	command := filepath.Join(t.TempDir(), "docker-fixture")
	// #nosec G306 -- executable test-owned command fixture.
	require.NoError(t, os.WriteFile(command, []byte(script), 0o700))
	return &compose.ComposeHelper{Docker: &docker.DockerHelper{DockerCommand: command}}
}

func ensureComposeWithFixture(
	t *testing.T,
	status config.ContainerStatus,
	options UpOptions,
) (*config.ContainerDetails, error) {
	t.Helper()
	r := &runner{workspaceConfig: &provider.AgentWorkspaceInfo{}}
	return r.ensureComposeContainer(t.Context(), &composeContainerParams{
		runParams: &runContainerParams{
			parsedConfig: &config.SubstitutedConfig{
				Config: &config.DevContainerConfig{
					Service: composeSecretTestServiceName,
				},
			},
			options: options,
		},
		composeHelper: composeRequireExistingFixture(t, status),
		project:       &composetypes.Project{Name: "require-existing"},
	})
}

func TestEnsureComposeContainerRequireExistingRefusesCreation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  config.ContainerStatus
		options UpOptions
	}{
		{name: "missing container", status: "", options: UpOptions{}},
		{
			name:    "recreate of a running container",
			status:  config.ContainerStatusRunning,
			options: UpOptions{CLIOptions: provider.CLIOptions{Recreate: true}},
		},
		{name: "stopped container that cannot be resumed", status: config.ContainerStatus("exited"), options: UpOptions{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.options.RequireExisting = true
			_, err := ensureComposeWithFixture(t, tc.status, tc.options)
			require.ErrorIs(t, err, ErrRequireExistingViolated)
		})
	}
}

func TestEnsureComposeContainerRequireExistingKeepsRunningContainer(t *testing.T) {
	got, err := ensureComposeWithFixture(
		t, config.ContainerStatusRunning, UpOptions{RequireExisting: true},
	)
	require.NoError(t, err)
	require.Equal(t, "fixture-container", got.ID)
}
