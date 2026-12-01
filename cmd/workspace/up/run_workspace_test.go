package up

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/ide/opener"
	"github.com/devsy-org/devsy/pkg/output"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/status"
	"github.com/devsy-org/devsy/pkg/task"
	"github.com/stretchr/testify/require"
)

const testRunWorkspaceID = "run-workspace-test"

type fakeProxyRoute struct{ client2.ProxyClient }

type fakeDaemonRoute struct{ client2.DaemonClient }

type fakeMachineRoute struct {
	client2.WorkspaceClient
	agentInfoErr error
	onAgentInfo  func()
}

func (f *fakeMachineRoute) AgentInfo(
	provider.CLIOptions,
) (string, *provider.AgentWorkspaceInfo, error) {
	if f.onAgentInfo != nil {
		f.onAgentInfo()
	}
	return "", nil, f.agentInfoErr
}

func gateEnabled(gate *interactiveStatusGate) bool {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	return gate.enabled
}

// isolateDevsyHome keeps the tests off the developer's own Devsy home.
func isolateDevsyHome(t *testing.T) {
	t.Helper()
	t.Setenv(config.EnvHome, t.TempDir())
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
}

// fakeDaemonClient serves the calls runWorkspace makes on a daemon workspace.
type fakeDaemonClient struct {
	client2.DaemonClient
	workspace *provider.Workspace
	result    *config2.Result
	upOptions []client2.UpOptions
}

func (f *fakeDaemonClient) Provider() string                     { return "" }
func (f *fakeDaemonClient) Context() string                      { return "" }
func (f *fakeDaemonClient) Workspace() string                    { return f.workspace.ID }
func (f *fakeDaemonClient) WorkspaceConfig() *provider.Workspace { return f.workspace }
func (f *fakeDaemonClient) Lock(context.Context) error           { return nil }
func (f *fakeDaemonClient) Unlock()                              {}

func (f *fakeDaemonClient) Up(
	_ context.Context,
	options client2.UpOptions,
) (*config2.Result, error) {
	f.upOptions = append(f.upOptions, options)
	return f.result, nil
}

// newDaemonRunClient needs the isolated home that newRunWorkspaceCmd sets up,
// because the saved result requires the workspace config on disk.
func newDaemonRunClient(t *testing.T) *fakeDaemonClient {
	t.Helper()
	workspace := &provider.Workspace{
		ID:      testRunWorkspaceID,
		UID:     "run-workspace-uid",
		Context: config.DefaultContext,
	}
	require.NoError(t, provider.SaveWorkspaceConfig(workspace))
	return &fakeDaemonClient{
		workspace: workspace,
		result: &config2.Result{
			SubstitutionContext: &config2.SubstitutionContext{
				ContainerWorkspaceFolder: "/workspaces/" + testRunWorkspaceID,
			},
		},
	}
}

func newRunWorkspaceCmd(t *testing.T) (*UpCmd, *task.Store) {
	t.Helper()
	store := isolatedTaskStore(t)
	tk, err := store.Create(task.CreateOptions{Command: "up"})
	require.NoError(t, err)
	require.NoError(t, tk.SetPID(os.Getpid()))
	cmd := &UpCmd{GlobalFlags: &flags.GlobalFlags{}, taskID: tk.ID()}
	cmd.ResultFormat = formatJSON
	cmd.Out = io.Discard
	cmd.IDELaunch = opener.LaunchSkip
	workerTask, err := cmd.openTask()
	require.NoError(t, err)
	cmd.workerTask = workerTask
	t.Cleanup(func() { _ = workerTask.ReleaseWorkerLock() })
	return cmd, store
}

func TestValidateInteractiveRouteMessages(t *testing.T) {
	tests := []struct {
		name        string
		interactive bool
		platform    bool
		client      client2.BaseWorkspaceClient
		wantErr     string
	}{
		{name: "flag off allows a proxy client", client: &fakeProxyRoute{}},
		{name: "flag off allows a daemon client", client: &fakeDaemonRoute{}},
		{name: "machine client is allowed", interactive: true, client: &fakeMachineRoute{}},
		{name: "unresolved client is allowed", interactive: true},
		{
			name:        "platform mode is rejected",
			interactive: true,
			platform:    true,
			client:      &fakeMachineRoute{},
			wantErr:     "--interactive-post-start is unsupported with platform-managed workspaces",
		},
		{
			name:        "proxy client is rejected",
			interactive: true,
			client:      &fakeProxyRoute{},
			wantErr:     "--interactive-post-start is unsupported with proxy workspaces",
		},
		{
			name:        "daemon client is rejected",
			interactive: true,
			client:      &fakeDaemonRoute{},
			wantErr:     "--interactive-post-start is unsupported with daemon workspaces",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd := &UpCmd{InteractivePostStart: tc.interactive}
			cmd.Platform.Enabled = tc.platform
			err := cmd.validateInteractiveRoute(tc.client)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tc.wantErr)
		})
	}
}

func TestRunWorkspaceRecordsSuccessOnTask(t *testing.T) {
	cmd, store := newRunWorkspaceCmd(t)
	client := newDaemonRunClient(t)

	err := cmd.runWorkspace(context.Background(), testConfig(), client)

	require.NoError(t, err)
	state, err := store.Get(cmd.taskID)
	require.NoError(t, err)
	require.Equal(t, task.StatusSucceeded, state.Status)
	require.Equal(t, client.result, state.Result)
	require.Equal(t, testRunWorkspaceID, state.WorkspaceID)
}

func TestRunWorkspaceWithoutInteractiveFlagSendsNoLifecycleTerminal(t *testing.T) {
	cmd, _ := newRunWorkspaceCmd(t)
	cmd.LifecycleTerminal = &provider.LifecycleTerminalRequest{Nonce: "stale"}
	client := newDaemonRunClient(t)

	require.NoError(t, cmd.runWorkspace(context.Background(), testConfig(), client))

	require.Nil(t, cmd.LifecycleTerminal)
	require.Len(t, client.upOptions, 1)
	require.Nil(t, client.upOptions[0].LifecycleTerminal)
}

func TestRunWorkspaceReturnsFinalizeErrorWithoutSucceedingTask(t *testing.T) {
	cmd, store := newRunWorkspaceCmd(t)
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	cmd.ConfigureSSH = true
	cmd.SSHConfigPath = filepath.Join(blocker, "config")

	err := cmd.runWorkspace(context.Background(), testConfig(), newDaemonRunClient(t))

	require.ErrorContains(t, err, "not-a-directory")
	state, getErr := store.Get(cmd.taskID)
	require.NoError(t, getErr)
	require.NotEqual(t, task.StatusSucceeded, state.Status)
}

func TestRunWorkspaceRejectsInteractiveDaemonRouteBeforeAnySideEffect(t *testing.T) {
	cmd, store := newRunWorkspaceCmd(t)
	cmd.InteractivePostStart = true
	stale := &provider.LifecycleTerminalRequest{Nonce: "stale"}
	cmd.LifecycleTerminal = stale
	client := newDaemonRunClient(t)
	before, err := store.Get(cmd.taskID)
	require.NoError(t, err)

	err = cmd.runWorkspace(context.Background(), testConfig(), client)

	require.EqualError(
		t,
		err,
		"--interactive-post-start is unsupported with daemon workspaces",
	)
	require.Same(t, stale, cmd.LifecycleTerminal, "the terminal request is left alone")
	require.Nil(t, cmd.statusReporter, "no status reporter is configured")
	require.Empty(t, client.upOptions, "up never starts")
	after, err := store.Get(cmd.taskID)
	require.NoError(t, err)
	require.Empty(t, after.WorkspaceID, "the task is not bound to the workspace")
	require.Equal(t, before.Status, after.Status)
}

func TestRunWorkspaceReturnsInvalidResultFormatError(t *testing.T) {
	t.Setenv("DEVSY_UI", "")
	cmd, store := newRunWorkspaceCmd(t)
	cmd.ResultFormat = "unknown-format"
	client := newDaemonRunClient(t)
	wantErr := func() string {
		_, err := output.ResolveMode(cmd.ResultFormat)
		require.Error(t, err)
		return err.Error()
	}()

	err := cmd.runWorkspace(context.Background(), testConfig(), client)

	require.EqualError(t, err, wantErr)
	require.Empty(t, client.upOptions, "up never starts")
	state, getErr := store.Get(cmd.taskID)
	require.NoError(t, getErr)
	require.Empty(t, state.WorkspaceID, "the task is not bound to the workspace")
	require.NotEqual(t, task.StatusSucceeded, state.Status)
}

func TestHeadlessProjectSecretsSkipsMissingWorkspaceConfig(t *testing.T) {
	cmd := &UpCmd{}
	cmd.GitTokenSecret = "env:BOOTSTRAP_TOKEN"

	project, err := cmd.headlessProjectSecrets(
		context.Background(),
		testConfig(),
		&fakeWorkspaceClient{},
	)

	require.NoError(t, err)
	require.Nil(t, project)
}

func TestHeadlessProjectSecretsResolvesBootstrapTokenBeforeDiscovery(t *testing.T) {
	isolateDevsyHome(t)
	client := newFailingProjectWorkspace(t)
	require.NoError(t, os.WriteFile(
		filepath.Join(client.config.Source.LocalFolder, ".devcontainer", "devcontainer.json"),
		[]byte(
			`{"customizations":{"devsy":{"secretSources":[{"name":"p","type":"sops","path":"../escape.yaml"}]}}}`,
		),
		0o600,
	))
	cmd := &UpCmd{}
	cmd.GitTokenSecret = "sops:p/TOKEN"

	_, err := cmd.headlessProjectSecrets(context.Background(), testConfig(), client)

	require.ErrorContains(t, err, "cannot resolve bootstrap secret")
	require.NotContains(t, err.Error(), "load project secret source")
}

func TestDevsyUpMachineSSHClosesLifecycleTerminalOwner(t *testing.T) {
	gate := newInteractiveStatusGate(status.Nop(), io.Discard, true)
	cmd := &UpCmd{statusReporter: gate}
	cmd.LifecycleTerminal = &provider.LifecycleTerminalRequest{Nonce: "nonce"}
	client := &fakeMachineRoute{
		agentInfoErr: errors.New("agent info unavailable"),
		onAgentInfo: func() {
			require.True(t, gateEnabled(gate), "the owner takes over the status gate")
		},
	}

	_, err := cmd.devsyUpMachineSSH(context.Background(), testConfig(), client)

	require.EqualError(t, err, "get agent info: agent info unavailable")
	require.False(t, gateEnabled(gate), "closing the owner hands the status gate back")
}

func TestDevsyUpMachineSSHWithoutLifecycleTerminalLeavesStatusGate(t *testing.T) {
	gate := newInteractiveStatusGate(status.Nop(), io.Discard, true)
	cmd := &UpCmd{statusReporter: gate}
	client := &fakeMachineRoute{
		agentInfoErr: errors.New("agent info unavailable"),
		onAgentInfo: func() {
			require.False(t, gateEnabled(gate), "no owner means the status gate is untouched")
		},
	}

	_, err := cmd.devsyUpMachineSSH(context.Background(), testConfig(), client)

	require.EqualError(t, err, "get agent info: agent info unavailable")
	require.False(t, gateEnabled(gate))
}
