//go:build !windows

package agentcontainer

import (
	"os"
	"os/user"
	"testing"

	"github.com/devsy-org/devsy/internal/devcontainer/setup"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

type deferredHookHandoffCase struct {
	name         string
	waitFor      setup.LifecyclePhase
	cli          provider.ContainerOptions
	postCreate   types.LifecycleHook
	wantOutput   string
	wantDeferred []setup.LifecyclePhase
	wantFailure  bool
}

func TestDeferredHookHandoff(t *testing.T) {
	postCreate := types.LifecycleHook{"": {"echo create >> hooks.log"}}
	deferredStart := []setup.LifecyclePhase{setup.PhasePostStart}
	bothDeferred := []setup.LifecyclePhase{setup.PhasePostCreate, setup.PhasePostStart}
	const orderedOutput = "create\nstart\n"
	cases := []deferredHookHandoffCase{
		{
			name:    "skipped boundary",
			waitFor: setup.PhasePostCreate,
			cli:     provider.ContainerOptions{SkipPostCreate: true},
			postCreate: types.LifecycleHook{
				"fails":  {"exit 7"},
				"writes": {"echo unexpected >> hooks.log"},
			},
			wantOutput:   "start\n",
			wantDeferred: deferredStart,
		},
		{
			name:         "skipped later phase",
			cli:          provider.ContainerOptions{SkipPostStart: true},
			postCreate:   postCreate,
			wantOutput:   "create\n",
			wantDeferred: []setup.LifecyclePhase{setup.PhasePostCreate},
		},
		{
			name:         "wait floor raises configured boundary",
			cli:          provider.ContainerOptions{WaitFor: string(setup.PhasePostCreate)},
			postCreate:   postCreate,
			wantOutput:   orderedOutput,
			wantDeferred: deferredStart,
		},
		{
			name:         "wait floor does not lower configured boundary",
			waitFor:      setup.PhasePostCreate,
			cli:          provider.ContainerOptions{WaitFor: string(setup.PhaseUpdateContent)},
			postCreate:   postCreate,
			wantOutput:   orderedOutput,
			wantDeferred: deferredStart,
		},
		{
			name:         "ordinary phase order",
			postCreate:   postCreate,
			wantOutput:   orderedOutput,
			wantDeferred: bothDeferred,
		},
		{
			name:         "failure blocks later phase",
			postCreate:   types.LifecycleHook{"": {"echo create >> hooks.log; exit 7"}},
			wantOutput:   "create\n",
			wantDeferred: bothDeferred,
			wantFailure:  true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { verifyDeferredHookHandoff(t, tc) })
	}
}

func verifyDeferredHookHandoff(t *testing.T, tc deferredHookHandoffCase) {
	t.Helper()
	dir := t.TempDir()
	current, err := user.Current()
	require.NoError(t, err)
	info := &config.Result{
		MergedConfig: &config.MergedDevContainerConfig{
			RemoteUser:         current.Username,
			UserEnvProbe:       string(config.NoneProbe),
			WaitFor:            string(tc.waitFor),
			PostCreateCommands: []types.LifecycleHook{tc.postCreate},
			PostStartCommands:  []types.LifecycleHook{{"": {"echo start >> hooks.log"}}},
		},
		ContainerDetails:    &config.ContainerDetails{},
		SubstitutionContext: &config.SubstitutionContext{ContainerWorkspaceFolder: dir},
	}
	state := &containerState{
		workspaceInfo: &provider.ContainerWorkspaceInfo{CLIOptions: tc.cli},
		setupInfo:     info,
	}
	worker := parseDeferredHookHandoff(t, state)
	replayedInfo, err := worker.decodeSetupInfo()
	require.NoError(t, err)
	session := newHookTestRun(t)
	err = worker.runHooks(session.Context(t.Context()), replayedInfo, nil, nil)
	if tc.wantFailure {
		require.ErrorContains(t, err, "deferred lifecycle hooks")
	} else {
		require.NoError(t, err)
	}
	session.Finish(err, true)
	require.Equal(t, tc.wantDeferred, deferredPhases(t, session))

	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, root.Close()) })
	output, err := root.ReadFile("hooks.log")
	require.NoError(t, err)
	require.Equal(t, tc.wantOutput, string(output))
}

func parseDeferredHookHandoff(t *testing.T, state *containerState) *DeferredHooksCmd {
	t.Helper()
	payload, err := compressSetupInfo(state.setupInfo)
	require.NoError(t, err)
	launch, err := (&SetupContainerCmd{}).deferredHooksCommand(state, payload)
	require.NoError(t, err)
	worker := &DeferredHooksCmd{}
	require.NoError(t, worker.command().ParseFlags(launch.Args[5:]))
	return worker
}

func deferredPhases(t *testing.T, session *workspacelogs.Session) []setup.LifecyclePhase {
	t.Helper()
	read, err := session.Store.Read(workspacelogs.ReadRequest{RunID: session.RunID})
	require.NoError(t, err)
	var phases []setup.LifecyclePhase
	for _, rec := range read.Records {
		if rec.State == workspacelogs.InvocationDeferred {
			phases = append(phases, setup.LifecyclePhase(rec.Hook))
		}
	}
	return phases
}

func newHookTestRun(t *testing.T) *workspacelogs.Session {
	t.Helper()
	store, err := workspacelogs.Open(workspacelogs.Options{Root: t.TempDir()})
	require.NoError(t, err)
	session := workspacelogs.StartSessionIn(store, workspacelogs.SessionOptions{
		Run:      workspacelogs.RunSpec{Context: "default", Command: "up"},
		Location: workspacelogs.LocationContainer,
	})
	require.NotNil(t, session)
	return session
}

func TestPostAttachWorkerSelection(t *testing.T) {
	commands := []types.LifecycleHook{{"": {"exit 7"}}}
	cases := []struct {
		name      string
		commands  []types.LifecycleHook
		options   provider.ContainerOptions
		wantCount int
	}{
		{name: "configured", commands: commands, wantCount: 2},
		{
			name: "explicitly skipped", commands: commands, wantCount: 1,
			options: provider.ContainerOptions{SkipPostAttach: true},
		},
		{
			name: "foreground only", commands: commands, wantCount: 1,
			options: provider.ContainerOptions{SkipNonBlockingCommands: true},
		},
		{name: "not configured", wantCount: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session := newHookTestRun(t)
			state := &containerState{
				workspaceInfo: &provider.ContainerWorkspaceInfo{
					CLIOptions: tc.options,
				},
				setupInfo: &config.Result{
					MergedConfig: &config.MergedDevContainerConfig{PostAttachCommands: tc.commands},
				},
				run: &containerRun{session: session},
			}
			selected := state.reserveHookWorkers(setup.DeferredHooks{})
			state.run.sealDiscovery()
			session.Finish(nil, false)
			manifest, err := session.Store.Manifest(session.RunID)
			require.NoError(t, err)
			require.Equal(t, tc.wantCount > 1, selected.postAttach)
			require.Len(t, manifest.Producers, tc.wantCount)
		})
	}
}
