package connector

import (
	"context"
	"errors"
	"testing"

	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/internal/tunnel"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/stretchr/testify/require"
)

const (
	testContext = "default"
	// testWorkspaceID is the workspace ID the fixtures save and look up.
	testWorkspaceID = "app"
	// testWorkspaceUID is the UID of the fixture workspace.
	testWorkspaceUID = "uid-1"
	testUser         = "dev"
	testRoot         = "root"
	evLock           = "lock"
	evUnlock         = "unlock"
	evStart          = "start"
	evCreate         = "create"
)

// fakeMachine is a machine-provider client that records the calls the
// connector makes before any transport starts.
type fakeMachine struct {
	client.WorkspaceClient

	ws       *provider.Workspace
	statuses []client.Status
	lockErr  error
	events   []string
}

func (f *fakeMachine) WorkspaceConfig() *provider.Workspace { return f.ws }
func (f *fakeMachine) Workspace() string                    { return f.ws.ID }
func (f *fakeMachine) Provider() string                     { return "fake" }

func (f *fakeMachine) Lock(context.Context) error {
	if f.lockErr != nil {
		return f.lockErr
	}
	f.events = append(f.events, evLock)

	return nil
}

func (f *fakeMachine) Unlock() { f.events = append(f.events, evUnlock) }

func (f *fakeMachine) Status(context.Context, client.StatusOptions) (client.Status, error) {
	status := f.statuses[0]
	if len(f.statuses) > 1 {
		f.statuses = f.statuses[1:]
	}

	return status, nil
}

func (f *fakeMachine) Start(context.Context) error {
	f.events = append(f.events, evStart)

	return nil
}

func (f *fakeMachine) Create(context.Context) error {
	f.events = append(f.events, evCreate)

	return nil
}

func (f *fakeMachine) AgentInfo(provider.CLIOptions) (string, *provider.AgentWorkspaceInfo, error) {
	return "", &provider.AgentWorkspaceInfo{}, nil
}

type fakeProxy struct {
	client.ProxyClient

	ws *provider.Workspace
}

func (f *fakeProxy) WorkspaceConfig() *provider.Workspace { return f.ws }
func (f *fakeProxy) Workspace() string                    { return f.ws.ID }
func (f *fakeProxy) Provider() string                     { return "fake-proxy" }

type fakeBase struct {
	client.BaseWorkspaceClient

	ws *provider.Workspace
}

func (f *fakeBase) WorkspaceConfig() *provider.Workspace { return f.ws }

type harness struct {
	t       *testing.T
	conn    *Connector
	loaded  int
	chained []finalSpec
}

func newHarness(t *testing.T, cl client.BaseWorkspaceClient) *harness {
	t.Helper()
	t.Setenv(config.EnvHome, t.TempDir())
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	h := &harness{t: t}
	h.conn = &Connector{
		loadConfig: func(string) (*config.Config, error) {
			h.loaded++

			return &config.Config{}, nil
		},
		loadClient: func(*config.Config, string) (client.BaseWorkspaceClient, error) { return cl, nil },
		chain: func(_ context.Context, _ runner, spec finalSpec) (*gateway.BackendConn, error) {
			h.chained = append(h.chained, spec)
			if spec.onReady != nil {
				spec.onReady()
			}

			return gateway.NewBackendConn(nil, nil), nil
		},
	}

	return h
}

func saveRecord(t *testing.T, ws *provider.Workspace) {
	t.Helper()
	require.NoError(t, provider.SaveWorkspaceConfig(ws))
}

func testGrant() gateway.Grant {
	return gateway.Grant{
		ID:           "g-" + "0123456789abcdef0123456789abcdef",
		Context:      testContext,
		WorkspaceUID: testWorkspaceUID,
		RunAsUser:    testUser,
		UID:          1000,
		GID:          1001,
	}
}

func decisionFor(g gateway.Grant) gateway.Decision { return gateway.Decision{Grant: g} }

func newWorkspace() *provider.Workspace {
	return &provider.Workspace{ID: testWorkspaceID, UID: testWorkspaceUID, Context: testContext}
}

func TestOpenRejectsUnsafeGrantsBeforeAnyLookup(t *testing.T) {
	h := newHarness(t, &fakeMachine{ws: newWorkspace()})
	for name, mutate := range map[string]func(*gateway.Grant){
		"root name": func(g *gateway.Grant) { g.RunAsUser = testRoot },
		"empty":     func(g *gateway.Grant) { g.RunAsUser = "" },
		"uid zero":  func(g *gateway.Grant) { g.UID = 0 },
		"gid zero":  func(g *gateway.Grant) { g.GID = 0 },
	} {
		g := testGrant()
		mutate(&g)
		_, err := h.conn.Open(context.Background(), decisionFor(g))
		require.ErrorIs(t, err, ErrUnsafeIdentity, name)
	}
	require.Zero(t, h.loaded, "no lookup or provider work for an unsafe grant")
}

func TestOpenStartsStoppedWorkspaceWithoutCreatingAndReleasesLockWhenReady(t *testing.T) {
	ws := newWorkspace()
	saveRecordWithHome(t, ws)
	fm := &fakeMachine{
		ws:       ws,
		statuses: []client.Status{client.StatusStopped, client.StatusRunning},
	}
	h := newHarnessKeepingHome(t, fm)

	bc, err := h.conn.Open(context.Background(), decisionFor(testGrant()))
	require.NoError(t, err)
	require.NotNil(t, bc)
	require.Equal(t, []string{evLock, evStart, evUnlock}, fm.events,
		"lock, start the existing machine, release once the final connection is ready")
	require.Len(t, h.chained, 1)
	cmd := tunnel.BuildSSHServerCommand(h.chained[0].command)
	require.Contains(t, cmd, "--track-activity")
	require.Contains(t, cmd, "--require-uid=1000")
	require.Contains(t, cmd, "--require-gid=1001")
	require.Equal(
		t,
		testUser,
		h.chained[0].user,
		"the final client uses the grant's account, not the SSH username",
	)
}

func TestOpenNeverCreatesAMissingWorkspace(t *testing.T) {
	ws := newWorkspace()
	saveRecordWithHome(t, ws)
	fm := &fakeMachine{ws: ws, statuses: []client.Status{client.StatusNotFound}}
	h := newHarnessKeepingHome(t, fm)

	_, err := h.conn.Open(context.Background(), decisionFor(testGrant()))
	require.ErrorContains(t, err, "workspace not found")
	require.Equal(t, []string{evLock, evUnlock}, fm.events, "no create, no start, lock released")
	require.Empty(t, h.chained)
}

func TestOpenRechecksUIDUnderTheLock(t *testing.T) {
	ws := newWorkspace()
	// The record on disk was recreated with a new UID after the first lookup.
	onDisk := &provider.Workspace{ID: testWorkspaceID, UID: "uid-recreated", Context: testContext}
	saveRecordWithHome(t, onDisk)
	fm := &fakeMachine{ws: ws, statuses: []client.Status{client.StatusStopped}}
	h := newHarnessKeepingHome(t, fm)

	_, err := h.conn.Open(context.Background(), decisionFor(testGrant()))
	require.ErrorIs(t, err, ErrWorkspaceChanged)
	require.Equal(t, []string{evLock, evUnlock}, fm.events, "no start for a changed workspace")
}

func TestOpenRejectsDeletedRecordUnderTheLock(t *testing.T) {
	ws := newWorkspace()
	h := newHarness(t, &fakeMachine{ws: ws, statuses: []client.Status{client.StatusRunning}})
	_, err := h.conn.Open(context.Background(), decisionFor(testGrant()))
	require.ErrorIs(t, err, ErrWorkspaceChanged)
}

func TestOpenRejectsMismatchedPlatformAndUnsupportedWorkspaces(t *testing.T) {
	platform := newWorkspace()
	platform.Platform = &provider.PlatformMetadata{}
	h := newHarness(t, &fakeMachine{ws: platform})
	_, err := h.conn.Open(context.Background(), decisionFor(testGrant()))
	require.ErrorIs(t, err, workspace.ErrPlatformManaged)

	other := newWorkspace()
	other.UID = "uid-other"
	h = newHarness(t, &fakeMachine{ws: other})
	_, err = h.conn.Open(context.Background(), decisionFor(testGrant()))
	require.ErrorIs(t, err, ErrWorkspaceChanged)

	h = newHarness(t, &fakeBase{ws: newWorkspace()})
	_, err = h.conn.Open(context.Background(), decisionFor(testGrant()))
	require.ErrorIs(t, err, ErrUnsupported)
}

func TestOpenLockFailureStartsNothing(t *testing.T) {
	boom := errors.New("locked elsewhere")
	fm := &fakeMachine{ws: newWorkspace(), lockErr: boom}
	h := newHarness(t, fm)
	_, err := h.conn.Open(context.Background(), decisionFor(testGrant()))
	require.ErrorIs(t, err, boom)
	require.Empty(t, fm.events)
	require.Empty(t, h.chained)
}

func TestOpenProxyUsesTransportWithoutLockOrStart(t *testing.T) {
	fp := &fakeProxy{ws: newWorkspace()}
	h := newHarness(t, fp)
	bc, err := h.conn.Open(context.Background(), decisionFor(testGrant()))
	require.NoError(t, err)
	require.NotNil(t, bc)
	require.Len(t, h.chained, 1)
	require.Equal(t, testUser, h.chained[0].user)
}

// saveRecordWithHome points the path manager at a fresh home and saves ws.
func saveRecordWithHome(t *testing.T, ws *provider.Workspace) {
	t.Helper()
	t.Setenv(config.EnvHome, t.TempDir())
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	saveRecord(t, ws)
}

// newHarnessKeepingHome builds a harness without resetting the home that
// saveRecordWithHome prepared.
func newHarnessKeepingHome(t *testing.T, cl client.BaseWorkspaceClient) *harness {
	t.Helper()
	h := &harness{t: t}
	h.conn = &Connector{
		loadConfig: func(string) (*config.Config, error) { return &config.Config{}, nil },
		loadClient: func(*config.Config, string) (client.BaseWorkspaceClient, error) { return cl, nil },
		chain: func(_ context.Context, _ runner, spec finalSpec) (*gateway.BackendConn, error) {
			h.chained = append(h.chained, spec)
			if spec.onReady != nil {
				spec.onReady()
			}

			return gateway.NewBackendConn(nil, nil), nil
		},
	}

	return h
}
