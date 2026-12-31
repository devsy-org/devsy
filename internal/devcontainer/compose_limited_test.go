package devcontainer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/compose"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/status"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	limitTestNetwork = "devsy-limit-fixture"
	limitTestPeer    = "peer-id"
	limitTestOther   = "other-id"
	limitTestUp      = "up"
)

type limitedComposeDriver struct {
	mockDriver
	helper *compose.ComposeHelper
	calls  string
}

func (d *limitedComposeDriver) DockerHelper() (*docker.DockerHelper, error) {
	return d.helper.Docker, nil
}

func (d *limitedComposeDriver) ComposeHelper() (*compose.ComposeHelper, error) {
	return d.helper, nil
}

func (d *limitedComposeDriver) FindDevContainer(
	ctx context.Context,
	workspaceID string,
) (*config.ContainerDetails, error) {
	details, err := d.mockDriver.FindDevContainer(ctx, workspaceID)
	if details != nil && details.State.Status == config.ContainerStatusExited {
		contents, _ := os.ReadFile(filepath.Clean(d.calls))
		if strings.Contains(string(contents), "start "+testContainerID+" ") {
			details.State.Status = config.ContainerStatusRunning
		}
	}
	return details, err
}

func newLimitedComposeFixture(
	t *testing.T,
	appStatus config.ContainerStatus,
) (*runner, *limitedComposeDriver) {
	t.Helper()
	dir := t.TempDir()
	callsFile := filepath.Join(dir, "calls")
	inspectFile := filepath.Join(dir, "inspect.json")
	t.Setenv("DEVSY_LIMIT_TEST_CALLS", callsFile)
	t.Setenv("DEVSY_LIMIT_TEST_INSPECT", inspectFile)
	t.Setenv("DEVSY_HOME", filepath.Join(dir, "devsy-home"))
	helper := composeScript(
		t,
		`if [ "$1" = "--version" ]; then echo "Docker version 29.0.0"; exit; fi
printf '%s\n' "$*" >> "$DEVSY_LIMIT_TEST_CALLS"
case "$1:$2" in
  ps:--quiet) printf '%s\n' `+testContainerID+` `+limitTestPeer+` `+limitTestOther+`;;
  container:inspect) cat "$DEVSY_LIMIT_TEST_INSPECT";;
  start:*|stop:*|rm:-f|network:rm|volume:rm) ;;
  network:ls) printf '%s\n' fixture-network-id;;
  volume:ls) printf '%s\n' fixture-volume;;
  *) exit 48;;
esac`,
	)
	helper.Docker = &docker.DockerHelper{DockerCommand: helper.Command}
	base := mockDriver{findResult: limitedFixtureDetails(dir, appStatus)}
	d := &limitedComposeDriver{
		helper:     helper,
		calls:      callsFile,
		mockDriver: base,
	}
	inspect := []map[string]any{
		limitedFixtureInspect(
			testContainerID,
			limitTestNetwork,
			appStatus == config.ContainerStatusRunning,
		),
		limitedFixtureInspect(limitTestOther, "ordinary", true),
		limitedFixtureInspect(limitTestPeer, limitTestNetwork, false),
	}
	data, err := json.Marshal(inspect)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(inspectFile, data, 0o600))
	r := newTestRunner(d)
	r.workspaceConfig.Workspace = &provider.Workspace{ID: testWorkspace}
	r.workspaceConfig.Agent.Docker.Path = helper.Command
	r.workspaceConfig.LastDevContainerConfig = &config.DevContainerConfigWithPath{
		Config: &config.DevContainerConfig{
			Service:           composeSecretTestServiceName,
			DockerComposeFile: []string{structuralComposeFile},
		},
		Path: ".devcontainer.json",
	}
	r.localWorkspaceFolder = dir
	return r, d
}

func limitedFixtureDetails(dir string, state config.ContainerStatus) *config.ContainerDetails {
	return &config.ContainerDetails{
		ID:    testContainerID,
		State: config.ContainerDetailsState{Status: state},
		Config: config.ContainerDetailsConfig{Labels: map[string]string{
			pkgconfig.ComposeProjectLabel: composeTestProject,
			pkgconfig.ComposeServiceLabel: composeSecretTestServiceName,
			ConfigFilesLabel:              filepath.Join(dir, structuralComposeFile),
		}},
	}
}

func limitedFixtureInspect(id, network string, running bool) map[string]any {
	return map[string]any{
		"ID":    id,
		"State": map[string]bool{"Running": running},
		"NetworkSettings": map[string]any{
			"Networks": map[string]struct{}{network: {}},
		},
	}
}

func (d *limitedComposeDriver) dockerCalls(t *testing.T) []string {
	t.Helper()
	contents, err := os.ReadFile(filepath.Clean(d.calls))
	require.NoError(t, err)
	return strings.Split(strings.TrimSpace(string(contents)), "\n")
}

type interruptComposeSetup struct {
	cancel context.CancelFunc
	seen   bool
}

func (s *interruptComposeSetup) Report(event status.Event) {
	if event.Phase == status.PhaseInjectingAgent && event.State == status.StateStarted {
		s.seen = true
		s.cancel()
	}
}

func TestLimitedComposeUpAndResumeIgnoreEditedProject(t *testing.T) {
	cliOptions := provider.CLIOptions{LimitedComposeProject: composeTestProject}
	for _, tc := range []struct {
		name    string
		status  config.ContainerStatus
		options UpOptions
		starts  string
	}{
		{
			name:    limitTestUp,
			status:  config.ContainerStatusRunning,
			options: UpOptions{CLIOptions: cliOptions},
			starts:  "start " + limitTestPeer,
		},
		{
			name:    "resume",
			status:  config.ContainerStatusExited,
			options: UpOptions{NoBuild: true, RequireExisting: true},
			starts:  "start " + testContainerID + " " + limitTestPeer,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, d := newLimitedComposeFixture(t, tc.status)
			writeEditedCompose(t, r.localWorkspaceFolder)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reporter := &interruptComposeSetup{cancel: cancel}

			_, err := r.Up(ctx, tc.options, time.Second, reporter)
			require.Error(t, err)
			require.True(t, reporter.seen, "did not resume setup: %v", err)
			assert.Equal(
				t,
				append(composeDiscoveryCalls(), "start "+limitTestNetwork+"-proxy", tc.starts),
				d.dockerCalls(t),
			)
		})
	}
}

func writeEditedCompose(t *testing.T, dir string) {
	t.Helper()
	composeFile := `name: changed-project
services:
  edited:
    image: edited-image
    pre_stop:
      - command: /bin/true
        privileged: true
  extra:
    image: edited-image
    privileged: true
    volumes: ["/:/host:ro"]
`
	devContainer := `{"dockerComposeFile":"compose.yaml","service":"edited","initializeCommand":"exit 73"}`
	require.NoError(
		t,
		os.WriteFile(filepath.Join(dir, structuralComposeFile), []byte(composeFile), 0o600),
	)
	require.NoError(
		t,
		os.WriteFile(filepath.Join(dir, ".devcontainer.json"), []byte(devContainer), 0o600),
	)
	require.NoError(
		t,
		os.WriteFile(filepath.Join(dir, ".env"), []byte("COMPOSE_PROJECT_NAME=changed\n"), 0o600),
	)
}

func TestLimitedComposeRefusesUpThatWouldReplaceTheContainer(t *testing.T) {
	for name, options := range map[string]provider.CLIOptions{
		"recreate": {Recreate: true},
		"reset":    {Reset: true},
		"prebuild": {Prebuild: true},
		"secret mount migration": {
			SecretsMount: []string{"API_KEY=value"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, d := newLimitedComposeFixture(t, config.ContainerStatusExited)
			writeEditedCompose(t, r.localWorkspaceFolder)
			_, err := r.Up(t.Context(), UpOptions{CLIOptions: options}, time.Second, nil)
			require.ErrorIs(t, err, netlimit.ErrLimitedChange)
			assert.Equal(t, composeDiscoveryCalls(), d.dockerCalls(t))
		})
	}
}

func TestLimitedComposeRefusesStandaloneBuild(t *testing.T) {
	r, d := newLimitedComposeFixture(t, config.ContainerStatusExited)
	writeEditedCompose(t, r.localWorkspaceFolder)
	_, err := r.Build(t.Context(), provider.BuildOptions{})
	require.ErrorIs(t, err, netlimit.ErrLimitedChange)
	assert.Equal(t, composeDiscoveryCalls(), d.dockerCalls(t))
}

func TestLimitedComposeWithMissingDevContainerRefusesUp(t *testing.T) {
	r, d := newLimitedComposeFixture(t, config.ContainerStatusExited)
	d.findResult = nil
	options := provider.CLIOptions{LimitedComposeProject: composeTestProject}
	_, err := r.Up(t.Context(), UpOptions{CLIOptions: options}, time.Second, nil)
	require.ErrorIs(t, err, netlimit.ErrLimitedComposeContainer)
	assert.Equal(t, composeDiscoveryCalls(), d.dockerCalls(t))
}

func TestLimitedComposeStopIgnoresHooksAndStopsOtherProjectContainers(t *testing.T) {
	r, d := newLimitedComposeFixture(t, config.ContainerStatusExited)
	writeEditedCompose(t, r.localWorkspaceFolder)
	require.NoError(t, r.Stop(t.Context()))
	assert.Equal(t, append(composeDiscoveryCalls(), "stop "+limitTestOther), d.dockerCalls(t))
}

func TestLimitedComposeMissingPrimaryPreservesUnmarkedService(t *testing.T) {
	r, d := newLimitedComposeFixture(t, config.ContainerStatusExited)
	d.findResult = nil
	r.workspaceConfig.Agent.Local = pkgconfig.BoolTrue
	ws := r.workspaceConfig.Workspace
	ws.Context = pkgconfig.DefaultContext
	require.NoError(t, provider.SaveWorkspaceConfig(ws))
	var state netlimit.State
	raw := `{"compose":{"project":"` + composeTestProject + `"}}`
	require.NoError(t, json.Unmarshal([]byte(raw), &state))
	require.NoError(t, state.Save(ws.Context, ws.ID))
	peer := limitedFixtureInspect(limitTestPeer, limitTestNetwork, true)
	writeFile(
		t,
		os.Getenv("DEVSY_LIMIT_TEST_INSPECT"),
		marshalConfigValue(t, []map[string]any{peer}),
	)
	require.ErrorContains(t, r.Stop(t.Context()), "main container missing")
	err := r.Delete(t.Context(), DeleteOptions{RemoveVolumes: true})
	require.ErrorIs(t, err, ErrTeardownPreflight)
	require.ErrorContains(t, err, composeTestProject)
	assert.Equal(t, slices.Repeat(composeDiscoveryCalls(), 2), d.dockerCalls(t))
}

func TestLimitedComposeDeleteIgnoresHooksAndOnlyRemovesRequestedVolumes(t *testing.T) {
	for _, remove := range []bool{false, true} {
		t.Run(
			map[bool]string{false: "keep volumes", true: "remove volumes"}[remove],
			func(t *testing.T) {
				r, d := newLimitedComposeFixture(t, config.ContainerStatusRunning)
				writeEditedCompose(t, r.localWorkspaceFolder)
				require.NoError(t, r.Delete(t.Context(), DeleteOptions{RemoveVolumes: remove}))
				want := append(composeDiscoveryCalls(),
					"rm -f "+testContainerID+" "+limitTestOther+" "+limitTestPeer,
					"network ls -q --filter label=com.docker.compose.project="+composeTestProject,
					"network rm fixture-network-id")
				if remove {
					want = append(
						want,
						"volume ls -q --filter label=com.docker.compose.project="+composeTestProject,
						"volume rm fixture-volume",
					)
				}
				assert.Equal(t, want, d.dockerCalls(t))
			},
		)
	}
}

func TestComposeProjectRefusesUnsafeLifecycle(t *testing.T) {
	const unreadable = "cannot verify compose container ownership"
	for _, tc := range []struct {
		name          string
		contract      string
		inspectFailed bool
		want          string
	}{
		{name: "foreign", contract: `{"workspace":"another"}`, want: "different workspace"},
		{name: "damaged", contract: `{`, want: unreadable},
		{name: "missing owner", contract: `{}`, want: unreadable},
		{name: "empty owner label", want: unreadable},
		{name: "inspection failed", inspectFailed: true, want: "exit status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, d := newLimitedComposeFixture(t, config.ContainerStatusExited)
			writeEditedCompose(t, r.localWorkspaceFolder)
			path := filepath.Join(t.TempDir(), "project.json")
			t.Setenv("DEVSY_LIMIT_TEST_INSPECT", path)
			if !tc.inspectFailed {
				members := []map[string]any{
					limitedFixtureInspect(testContainerID, limitTestNetwork, false),
					limitedFixtureInspect(limitTestOther, "ordinary", true),
					limitedFixtureInspect(limitTestPeer, limitTestNetwork, false),
				}
				members[2]["Config"] = config.ContainerDetailsConfig{Labels: map[string]string{
					pkgconfig.ComposeContractLabel: tc.contract,
				}}
				writeFile(t, path, marshalConfigValue(t, members))
			}
			require.ErrorContains(t, r.Stop(t.Context()), tc.want)
			err := r.Delete(t.Context(), DeleteOptions{RemoveVolumes: true})
			require.ErrorIs(t, err, ErrTeardownPreflight)
			require.ErrorContains(t, err, tc.want)
			_, err = r.Up(
				t.Context(),
				UpOptions{NoBuild: true, RequireExisting: true},
				time.Second,
				nil,
			)
			require.ErrorContains(t, err, tc.want)
			assert.Equal(t, slices.Repeat(composeDiscoveryCalls(), 3), d.dockerCalls(t))
		})
	}
}

func TestComposePreliminaryStopPreservesMixedProject(t *testing.T) {
	r, d := newLimitedComposeFixture(t, config.ContainerStatusRunning)
	r.workspaceConfig.LastDevContainerConfig.Config.ShutdownAction = config.ShutdownActionStopContainer
	peer := limitedFixtureInspect(limitTestPeer, "ordinary", false)
	peer["Config"] = config.ContainerDetailsConfig{Labels: map[string]string{
		pkgconfig.ComposeContractLabel: `{"workspace":"another"}`,
	}}
	path := filepath.Join(t.TempDir(), "project.json")
	t.Setenv("DEVSY_LIMIT_TEST_INSPECT", path)
	writeFile(t, path, marshalConfigValue(t, []map[string]any{
		limitedFixtureInspect(testContainerID, "ordinary", true),
		limitedFixtureInspect(limitTestOther, "ordinary", true),
		peer,
	}))
	require.ErrorContains(t, r.Stop(t.Context()), "different workspace")
	assert.False(t, d.stopCalled)
}

func composeDiscoveryCalls() []string {
	return []string{
		"ps --quiet --no-trunc --filter label=com.docker.compose.project=" + composeTestProject + " --all",
		"container inspect " + testContainerID + " " + limitTestOther + " " + limitTestPeer,
	}
}
