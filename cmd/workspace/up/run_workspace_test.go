package up

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agent/tunnel"
	"github.com/devsy-org/devsy/internal/agent/tunnelserver"
	"github.com/devsy-org/devsy/internal/ide/opener"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/task"
	"github.com/devsy-org/devsy/internal/trust"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

const testRunWorkspaceID = "run-workspace-test"

type fakeProxyRoute struct{ client2.ProxyClient }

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

type fakeRunClient struct {
	client2.ProxyClient
	workspace *provider.Workspace
	result    *config2.Result
	upOptions []client2.UpOptions
}

func (f *fakeRunClient) Provider() string                     { return "" }
func (f *fakeRunClient) Context() string                      { return "" }
func (f *fakeRunClient) Workspace() string                    { return f.workspace.ID }
func (f *fakeRunClient) WorkspaceConfig() *provider.Workspace { return f.workspace }
func (f *fakeRunClient) Lock(context.Context) error           { return nil }
func (f *fakeRunClient) Unlock()                              {}

func (f *fakeRunClient) Up(ctx context.Context, options client2.UpOptions) error {
	f.upOptions = append(f.upOptions, options)
	tunnelClient, err := tunnelserver.NewTunnelClient(
		options.Stdin,
		options.Stdout.(io.WriteCloser),
	)
	if err != nil {
		return err
	}
	data, err := json.Marshal(f.result)
	if err != nil {
		return err
	}
	_, err = tunnelClient.SendResult(ctx, &tunnel.Message{Message: string(data)})
	return err
}

// newRunClient needs the isolated home that newRunWorkspaceCmd sets up,
// because the saved result requires the workspace config on disk.
func newRunClient(t *testing.T) *fakeRunClient {
	t.Helper()
	workspace := &provider.Workspace{
		ID:      testRunWorkspaceID,
		UID:     "run-workspace-uid",
		Context: config.DefaultContext,
	}
	require.NoError(t, provider.SaveWorkspaceConfig(workspace))
	return &fakeRunClient{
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

func TestNoEditorDoesNotReportALaunch(t *testing.T) {
	for _, tc := range []struct {
		ide  string
		mode opener.IDELaunchMode
	}{
		{string(config.IDENone), opener.LaunchAuto},
		{string(config.IDEVSCode), opener.LaunchSkip},
	} {
		t.Run(tc.ide, func(t *testing.T) {
			reporter := status.NewMemoryReporter()
			cmd := &UpCmd{IDELaunch: tc.mode, statusReporter: reporter}
			client := &fakeRunClient{workspace: &provider.Workspace{}}
			client.workspace.IDE.Name = tc.ide
			url, err := cmd.launchIDEPhase(t.Context(), &finalizeUpArgs{client: client})
			require.NoError(t, err)
			require.Empty(t, url)
			require.NoError(t, cmd.reportReady(t.Context()))
			events := reporter.Events()
			require.Len(t, events, 2)
			require.Equal(t, status.PhaseReady, events[0].Phase)
			require.Equal(t, status.StateSucceeded, events[1].State)
		})
	}
}

func TestPlatformUpDoesNotRequireLocalTrust(t *testing.T) {
	isolateDevsyHome(t)
	client := newRunClient(t)
	client.workspace.Source = provider.WorkspaceSource{GitRepository: "https://github.com/acme/app"}
	cmd := &UpCmd{RequireTrust: true}
	cmd.HostTrust = trust.Ask
	cfg := testConfig()

	result, err := cmd.dispatchTrusted(t.Context(), cfg, client)

	require.NoError(t, err)
	require.Equal(t, client.result, result)
	require.Len(t, client.upOptions, 1)
	require.Empty(t, client.upOptions[0].HostTrust)
}

func TestValidateInteractiveRouteMessages(t *testing.T) {
	tests := []struct {
		name        string
		interactive bool
		client      client2.BaseWorkspaceClient
		wantErr     string
	}{
		{name: "flag off allows a proxy client", client: &fakeProxyRoute{}},
		{name: "machine client is allowed", interactive: true, client: &fakeMachineRoute{}},
		{name: "unresolved client is allowed", interactive: true},
		{
			name:        "proxy client is rejected",
			interactive: true,
			client:      &fakeProxyRoute{},
			wantErr:     "--interactive-post-start is unsupported with proxy workspaces",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd := &UpCmd{InteractivePostStart: tc.interactive}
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
	client := newRunClient(t)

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
	client := newRunClient(t)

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

	err := cmd.runWorkspace(context.Background(), testConfig(), newRunClient(t))

	require.ErrorContains(t, err, "not-a-directory")
	state, getErr := store.Get(cmd.taskID)
	require.NoError(t, getErr)
	require.NotEqual(t, task.StatusSucceeded, state.Status)
}

func TestRunWorkspaceRejectsInteractiveProxyRouteBeforeAnySideEffect(t *testing.T) {
	cmd, store := newRunWorkspaceCmd(t)
	cmd.InteractivePostStart = true
	stale := &provider.LifecycleTerminalRequest{Nonce: "stale"}
	cmd.LifecycleTerminal = stale
	client := newRunClient(t)
	before, err := store.Get(cmd.taskID)
	require.NoError(t, err)

	err = cmd.runWorkspace(context.Background(), testConfig(), client)

	require.EqualError(
		t,
		err,
		"--interactive-post-start is unsupported with proxy workspaces",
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
	client := newRunClient(t)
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

func TestHeadlessBootstrapSkipsMissingWorkspaceConfig(t *testing.T) {
	cmd := &UpCmd{}
	cmd.GitTokenSecret = "env:BOOTSTRAP_TOKEN"

	err := cmd.prepareBootstrapForHeadless(
		context.Background(),
		testConfig(),
		&fakeWorkspaceClient{},
	)

	require.NoError(t, err)
}

func TestHeadlessSecretsResolveBootstrapTokenBeforeDiscovery(t *testing.T) {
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

	err := cmd.prepareHeadlessSecrets(context.Background(), testConfig(), client)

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
