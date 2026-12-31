//go:build !windows

package devcontainer

import (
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

func composeLookupFixture(t *testing.T, details *config.ContainerDetails) *docker.DockerHelper {
	t.Helper()
	inspectPath := filepath.Join(t.TempDir(), "inspect.json")
	listed := ""
	if details != nil {
		listed = details.ID
		writeFile(t, inspectPath, marshalConfigValue(t, []*config.ContainerDetails{details}))
	}
	t.Setenv("DEVSY_TEST_COMPOSE_INSPECT", inspectPath)
	script := composeScript(t, `case " $* " in
  *" ps "*) printf '%s' '`+listed+`' ;;
  *" inspect "*) cat "$DEVSY_TEST_COMPOSE_INSPECT" ;;
  *) exit 48 ;;
esac`)
	return &docker.DockerHelper{DockerCommand: script.Command}
}

func TestDeleteMissingPrimaryChecksSavedComposeProject(t *testing.T) {
	t.Setenv(pkgconfig.EnvHome, t.TempDir())
	script := composeScript(t, `exit 48`)
	script.Docker = &docker.DockerHelper{DockerCommand: script.Command}
	d := &limitedComposeDriver{helper: script}
	r := newTestRunner(d)
	ws := &provider.Workspace{Context: pkgconfig.DefaultContext, ID: testWorkspace}
	r.workspaceConfig.Workspace = ws
	r.workspaceConfig.Agent = provider.ProviderAgentConfig{Local: pkgconfig.BoolTrue}
	require.NoError(t, provider.SaveWorkspaceConfig(ws))
	require.NoError(t, r.Delete(t.Context(), DeleteOptions{}))
	result := &config.Result{ContainerDetails: &config.ContainerDetails{ID: testContainerID}}
	require.NoError(t, provider.SaveWorkspaceResult(ws, result))
	require.NoError(t, r.Delete(t.Context(), DeleteOptions{}))
	result.ContainerDetails.Config.Labels = map[string]string{
		pkgconfig.ComposeProjectLabel: composeTestProject,
	}
	require.NoError(t, provider.SaveWorkspaceResult(ws, result))
	err := r.Delete(t.Context(), DeleteOptions{})
	require.ErrorIs(t, err, ErrTeardownPreflight)
	require.ErrorContains(t, err, composeTestProject)
	require.ErrorContains(t, err, "exit status")
	dir, err := provider.GetWorkspaceDir(ws.Context, ws.ID)
	require.NoError(t, err)
	require.NoError(t, r.checkSavedComposeProject(t.Context(), composeTestProject, DeleteOptions{}))
	err = r.checkSavedComposeProject(t.Context(), "other", DeleteOptions{})
	require.ErrorContains(t, err, "exit status")
	writeFile(t, filepath.Join(dir, provider.WorkspaceResultFile), "{")
	require.ErrorIs(t, r.Delete(t.Context(), DeleteOptions{}), ErrTeardownPreflight)
}

func TestVerifyComposeRemovalChecksRequestedResources(t *testing.T) {
	r := newTestRunner(&mockDriver{})
	r.workspaceConfig.Agent = provider.ProviderAgentConfig{Local: pkgconfig.BoolTrue}
	for _, tc := range []struct {
		name   string
		script string
		want   string
	}{
		{"listing failed", `exit 48`, "exit status"},
		{"orphan", `echo orphan`, "still has containers"},
		{"volume in use", `if [ "$1" = volume ]; then echo data; fi`, "project volumes remain"},
		{"volume listing failed", `if [ "$1" = volume ]; then exit 48; fi`, "list Compose volumes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := composeScript(t, tc.script)
			helper := &docker.DockerHelper{DockerCommand: script.Command}
			err := r.verifyComposeRemoval(t.Context(), helper, composeTestProject, true)
			require.ErrorContains(t, err, tc.want)
			require.ErrorContains(t, err, composeTestProject)
		})
	}
	script := composeScript(t, `if [ "$1" = volume ]; then exit 48; fi`)
	helper := &docker.DockerHelper{DockerCommand: script.Command}
	require.NoError(t, r.verifyComposeRemoval(t.Context(), helper, composeTestProject, false))
}

func TestFindComposeContainerForUpRequiresCompleteInventory(t *testing.T) {
	inspected := marshalConfigValue(t, []config.ContainerDetails{{
		ID: requireExistingContainerID,
	}})
	for _, tc := range []struct {
		name   string
		script string
	}{
		{
			name: "filtered listing failure",
			script: `case " $* " in
  *" --filter label="*) exit 48 ;;
  *" ps "*) exit 0 ;;
  *) exit 48 ;;
esac`,
		},
		{
			name: "inspection failure",
			script: `case " $* " in
  *" --filter label="*) printf '%s\n' '` + requireExistingContainerID + `' ;;
  *" inspect "*) exit 48 ;;
  *) exit 48 ;;
esac`,
		},
		{
			name: "incomplete inspection",
			script: `case " $* " in
  *" --filter label="*) printf '%s\n' 'first-container' 'second-container' ;;
  *" inspect "*) printf '%s' '` + inspected + `' ;;
  *) exit 48 ;;
esac`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRunner(&mockDriver{})
			dockerScript := composeScript(t, tc.script)
			helper := &compose.ComposeHelper{
				Docker: &docker.DockerHelper{DockerCommand: dockerScript.Command},
			}
			params := composeLookupParams(helper, UpOptions{})

			_, err := r.findComposeContainerForUp(t.Context(), params)

			require.Error(t, err)
		})
	}
}

func ensureComposeWithFixture(
	t *testing.T,
	status config.ContainerStatus,
	options UpOptions,
) (*config.ContainerDetails, error) {
	t.Helper()
	var details *config.ContainerDetails
	if status != "" {
		details = &config.ContainerDetails{
			ID:    requireExistingContainerID,
			State: config.ContainerDetailsState{Status: status},
			Config: config.ContainerDetailsConfig{Labels: map[string]string{
				pkgconfig.ComposeProjectLabel: composeTestProject,
				pkgconfig.ComposeServiceLabel: composeSecretTestServiceName,
			}},
		}
	}
	r := newTestRunner(&mockDriver{})
	helper := &compose.ComposeHelper{Docker: composeLookupFixture(t, details)}
	return r.ensureComposeContainer(t.Context(), composeLookupParams(helper, options))
}

func composeLookupParams(helper *compose.ComposeHelper, options UpOptions) *composeContainerParams {
	return &composeContainerParams{
		runParams: &runContainerParams{
			parsedConfig: &config.SubstitutedConfig{
				Config: &config.DevContainerConfig{
					Service: composeSecretTestServiceName,
				},
			},
			options: options,
		},
		composeHelper: helper,
		project:       &composetypes.Project{Name: composeTestProject},
	}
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
		{name: "stopped container that cannot be resumed", status: config.ContainerStatusExited},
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
    grep -qx 'POSTGRES_TAG=16' "$DEVSY_TEST_COMPOSE_ENV_FILE" &&
      printf '%s\n' "$DEVSY_TEST_COMPOSE_RUNNING" > "$DEVSY_TEST_COMPOSE_INSPECT" ;;
  *) echo 'POSTGRES_TAG is required' >&2; exit 48 ;;
esac`)
	r := newTestRunner(&mockDriver{})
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
			pkgconfig.ComposeServiceLabel: composeSecretTestServiceName,
			composeInvocationLabel:        marshalConfigValue(t, invocation),
			composeContractLabel:          composeLookupContract(t, r.id),
		}},
	}
	helper.Docker = composeLookupFixture(t, details)
	running := *details
	running.State.Status = config.ContainerStatusRunning
	t.Setenv(
		"DEVSY_TEST_COMPOSE_RUNNING",
		marshalConfigValue(t, []config.ContainerDetails{running}),
	)
	started, err := r.ensureComposeContainer(
		t.Context(),
		composeLookupParams(helper, UpOptions{RequireExisting: true}),
	)
	require.NoError(t, err)
	require.Equal(t, details.ID, started.ID)
	require.Equal(t, config.ContainerStatusRunning, started.State.Status)
}

func composeLookupContract(t *testing.T, owner string) string {
	t.Helper()
	return marshalConfigValue(t, composeContract{
		Version:   1,
		Workspace: owner,
		Image:     composeTestImageID,
		Metadata:  metadataDigest(composeEmptyMetadata),
		Features:  composeTestFeatureDigest,
	})
}

func TestEnsureComposeContainerRejectsForeignOwner(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   config.ContainerStatus
		recreate bool
	}{
		{name: "stopped", status: config.ContainerStatusExited},
		{name: "stopped with recreate", status: config.ContainerStatusExited, recreate: true},
		{name: "running", status: config.ContainerStatusRunning},
		{name: "running with recreate", status: config.ContainerStatusRunning, recreate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRunner(&mockDriver{})
			marker := filepath.Join(t.TempDir(), "compose-invoked")
			t.Setenv("DEVSY_TEST_COMPOSE_MARKER", marker)
			helper := composeScript(t, `printf '%s\n' "$*" > "$DEVSY_TEST_COMPOSE_MARKER"; exit 48`)
			helper.Docker = composeLookupFixture(t, &config.ContainerDetails{
				ID:    requireExistingContainerID,
				State: config.ContainerDetailsState{Status: tc.status},
				Config: config.ContainerDetailsConfig{Labels: map[string]string{
					pkgconfig.ComposeProjectLabel: composeTestProject,
					pkgconfig.ComposeServiceLabel: composeSecretTestServiceName,
					composeContractLabel:          composeLookupContract(t, "foreign-workspace"),
				}},
			})
			params := composeLookupParams(helper, UpOptions{Recreate: tc.recreate})
			_, err := r.ensureComposeContainer(t.Context(), params)
			require.ErrorContains(
				t,
				err,
				"belongs to a different workspace; choose a distinct Compose project name",
			)
			require.NoFileExists(t, marker)
		})
	}
}

func TestComposeProjectChecksEveryService(t *testing.T) {
	r := newTestRunner(&mockDriver{})
	r.idLabels = []string{"custom-owner=" + r.id}
	params := composeLookupParams(nil, UpOptions{Recreate: true})
	labels := map[string]string{
		pkgconfig.ComposeProjectLabel: composeTestProject,
		pkgconfig.ComposeServiceLabel: "helper",
	}
	containers := []config.ContainerDetails{
		{Config: config.ContainerDetailsConfig{Labels: map[string]string{
			pkgconfig.ComposeProjectLabel: composeTestProject,
			pkgconfig.ComposeServiceLabel: composeSecretTestServiceName,
			composeContractLabel:          composeLookupContract(t, r.id),
			"custom-owner":                r.id,
		}}},
		{Config: config.ContainerDetailsConfig{Labels: labels}},
	}
	selected, err := r.selectComposeContainer(containers, params)
	require.NoError(t, err)
	require.Same(t, &containers[0], selected)
	labels[pkgconfig.DevcontainerIDLabel] = "base-ubuntu"
	selected, err = r.selectComposeContainer(containers, params)
	require.NoError(t, err)
	require.Same(t, &containers[0], selected)
	params.runParams.parsedConfig.Config.Service = labels[pkgconfig.ComposeServiceLabel]
	selected, err = r.selectComposeContainer(containers, params)
	require.NoError(t, err)
	require.Same(t, &containers[1], selected)
	params.runParams.parsedConfig.Config.Service = composeSecretTestServiceName
	labels[composeContractLabel] = composeLookupContract(t, "another-project-owner")
	_, err = r.selectComposeContainer(containers, params)
	require.ErrorContains(t, err, "different workspace")
	containers[1].State.Status = config.ContainerStatusRemoving
	selected, err = r.selectComposeContainer(containers, params)
	require.NoError(t, err)
	require.Same(t, &containers[0], selected)
}

func TestEnsureComposeContainerRequireExistingKeepsRunningContainer(t *testing.T) {
	got, err := ensureComposeWithFixture(
		t, config.ContainerStatusRunning, UpOptions{RequireExisting: true},
	)
	require.NoError(t, err)
	require.Equal(t, requireExistingContainerID, got.ID)
}
