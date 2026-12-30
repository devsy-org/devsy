//go:build !windows

package devcontainer

import (
	"os"
	"path/filepath"
	"testing"

	composetypes "github.com/compose-spec/compose-go/v2/types"
	"github.com/devsy-org/devsy/internal/compose"
	"github.com/devsy-org/devsy/internal/docker"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

const requireExistingContainerID = "fixture-container"

// composeRequireExistingFixture fakes `docker ps` and `docker inspect`. Any
// other command, such as a compose up, exits non-zero so a creation attempt
// cannot pass unnoticed.
func composeRequireExistingFixture(
	t *testing.T,
	status config.ContainerStatus,
) *compose.ComposeHelper {
	t.Helper()
	listed := requireExistingContainerID
	if status == "" {
		listed = ""
	}
	script := `#!/bin/sh
case " $* " in
  *" ps "*) echo ` + listed + ` ;;
  *" inspect "*) printf '[{"ID":"%s","State":{"Status":"%s"},"Config":{}}]\n' \
    '` + requireExistingContainerID + `' '` + string(status) + `' ;;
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

func TestComposeUpRestartsWithSavedEnvAndOverride(t *testing.T) {
	dir := t.TempDir()
	base := writeComposeFile(t, dir, "compose.yaml", "services:\n  app:\n    image: alpine\n")
	override := writeComposeFile(t, dir, "compose.dev.yaml", `services:
  db:
    image: postgres:${POSTGRES_TAG:?required}
`)
	envFile := filepath.Join(dir, ".devcontainer", ".env")
	writeFile(t, envFile, "POSTGRES_TAG=16\n")
	t.Setenv("DEVSY_TEST_COMPOSE_BASE", base)
	t.Setenv("DEVSY_TEST_COMPOSE_OVERRIDE", override)
	t.Setenv("DEVSY_TEST_COMPOSE_ENV_FILE", envFile)
	helper := composeScript(t, `case " $* " in
  *" ls "*)
    printf '[{"Name":"original","ConfigFiles":"%s,%s"}]\n' \
      "$DEVSY_TEST_COMPOSE_BASE" "$DEVSY_TEST_COMPOSE_OVERRIDE" ;;
  *" -f $DEVSY_TEST_COMPOSE_BASE -f $DEVSY_TEST_COMPOSE_OVERRIDE"\
" --env-file $DEVSY_TEST_COMPOSE_ENV_FILE up -d ")
    grep -qx 'POSTGRES_TAG=16' "$DEVSY_TEST_COMPOSE_ENV_FILE" ;;
  *) echo 'POSTGRES_TAG is required' >&2; exit 48 ;;
esac`)
	helper.Docker = composeRequireExistingFixture(t, config.ContainerStatusRunning).Docker
	invocation := composeInvocation{
		Version:   1,
		Directory: dir,
		Args:      []string{"-f", base, "-f", override, composeTestEnvFlag, envFile},
	}
	details := &config.ContainerDetails{
		ID:    requireExistingContainerID,
		State: config.ContainerDetailsState{Status: config.ContainerStatusExited},
		Config: config.ContainerDetailsConfig{Labels: map[string]string{
			pkgconfig.ComposeProjectLabel: composeTestProject,
			composeInvocationLabel:        marshalConfigValue(t, invocation),
		}},
	}
	started, ok := (&runner{}).tryStartExistingProject(t.Context(), &existingProjectParams{
		parsedConfig:  &config.SubstitutedConfig{Config: &config.DevContainerConfig{Service: app}},
		composeHelper: helper,
		project:       &composetypes.Project{Name: composeTestProject},
		container:     details,
	})
	require.True(t, ok, "the stopped workspace should start without falling back to a build")
	require.Equal(t, details.ID, started.ID)
	require.Equal(t, config.ContainerStatusRunning, started.State.Status)
}

func TestEnsureComposeContainerRequireExistingKeepsRunningContainer(t *testing.T) {
	got, err := ensureComposeWithFixture(
		t, config.ContainerStatusRunning, UpOptions{RequireExisting: true},
	)
	require.NoError(t, err)
	require.Equal(t, requireExistingContainerID, got.ID)
}
