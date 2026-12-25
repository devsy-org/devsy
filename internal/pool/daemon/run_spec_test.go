//go:build linux || darwin

package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/devsy-org/devsy/internal/pool/specbuild"
	"github.com/stretchr/testify/require"
)

const (
	socketBuildFile = "devcontainer.json"
	socketBuildRef  = "feature-test"
)

func TestSocketPreparedSpecRefusalCreatesNoSession(t *testing.T) {
	f := newFixture(t)
	capture := &spawnCapture{Backend: f.b}
	f.cfg.NewBackend = func(*session.Lock, *channel.Hub) Backend { return capture }
	fallback := f.cfg.SpawnSpec
	var fallbackCalled atomic.Bool
	f.cfg.SpawnSpec = func(s session.Session) provider.Spec {
		fallbackCalled.Store(true)
		return fallback(s)
	}
	req := socketBuildInputs(t)
	f.cfg.PrepareRun = func(ctx context.Context, ref string) (specbuild.Built, error) {
		input := req
		input.Ref = ref
		return specbuild.Prepare(ctx, input, socketImageResolver{})
	}
	stop, result := f.start(t, 0)
	defer stop()
	const run = `{"v":1,"op":"run","request_id":"work","ref":"feature-test","agent":{"argv":["agent"]}}`
	putSocketConfig(
		t,
		req,
		"parent.json",
		`{"postCreateCommand":"echo ${localEnv:PRIVATE_CANARY}"}`,
	)
	for _, tc := range []struct{ name, document string }{
		{"raw parent", `{"extends":"parent.json","image":"base:test","postCreateCommand":"echo safe"}`},
		{"raw command", `{"image":"base:test","postCreateCommand":"echo ${env:PRIVATE_CANARY}"}`},
		{"raw feature", `{"image":"base:test","features":{"./tool":{"nested":["${localEnv:PRIVATE_CANARY}"]}}}`},
		{"substituted context", `{"image":"base:test","build":{"context":"${localWorkspaceFolder}"}}`},
		{"workspace target", `{"image":"base:test","workspaceFolder":"/workspaces/a/../b"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			putSocketConfig(t, req, socketBuildFile, tc.document)
			rejected := socketQuery(t, f, run)
			require.Equal(
				t,
				invalidFrame("workspace configuration refused by spawn policy"),
				rejected,
			)
			require.Empty(t, socketQuery(t, f, `{"v":1,"op":"list"}`).Sessions)
		})
	}
	require.Empty(t, f.endReasons(t))
	require.Empty(t, f.b.log())
	require.Zero(t, countCalls(f, providertest.MethodSpawn))
	const folder = "/workspaces/prepared"
	putSocketConfig(t, req, socketBuildFile,
		`{"image":"base:test","workspaceFolder":"`+folder+`"}`)
	_, frames := openRun(t, f, run)
	accepted := nextFrame(t, frames)
	require.False(t, *accepted.Existing)
	require.Equal(t, float64(0), readExit(t, frames).Code)
	stop()
	require.NoError(t, receive(t, result))
	require.False(t, fallbackCalled.Load(), "prepared run must not call SpawnSpec")
	require.Equal(t, 1, countCalls(f, providertest.MethodSpawn))
	spawned := capture.spec.Load()
	require.NotNil(t, spawned)
	require.Equal(t, accepted.Session, spawned.Session)
	require.Equal(t, folder, spawned.WorkspaceFolder)
}

type spawnCapture struct {
	Backend
	spec atomic.Pointer[provider.Spec]
}

func (c *spawnCapture) Spawn(ctx context.Context, spec provider.Spec) error {
	c.spec.Store(&spec)
	return c.Backend.Spawn(ctx, spec)
}

func TestSocketPreparedRunReplaysWithoutPreparingAgain(t *testing.T) {
	f := newFixture(t)
	req := socketBuildInputs(t)
	putSocketConfig(t, req, socketBuildFile, `{"image":"base:test"}`)
	f.cfg.SpawnSpec = nil
	f.cfg.PrepareRun = func(ctx context.Context, ref string) (specbuild.Built, error) {
		input := req
		input.Ref = ref
		return specbuild.Prepare(ctx, input, socketImageResolver{})
	}
	f.b.QueueExec(provider.ExecResult{ExitCode: 7, Stderr: []byte("agent tail")}, nil)
	stop, result := f.start(t, 0)
	defer stop()
	const request = `{"v":1,"op":"run","request_id":"work","ref":"feature-test","agent":{"argv":["agent"]}}`
	_, frames := openRun(t, f, request)
	accepted := nextFrame(t, frames)
	require.Equal(t, frameAccepted, accepted.Type)
	require.False(t, *accepted.Existing)
	for _, state := range []session.State{
		session.StateSpawning, session.StateReady, session.StateBusy, session.StateReclaiming,
	} {
		require.Equal(t, state, nextFrame(t, frames).State)
	}
	tail := nextFrame(t, frames)
	require.Equal(t, "stderr", tail.Type)
	require.Equal(t, []byte("agent tail"), tail.Data)
	closed := readExit(t, frames)
	require.Equal(t, float64(7), closed.Code)
	require.Empty(t, f.b.Snapshot())

	require.NoError(t, os.Remove(filepath.Join(req.SourceDir, socketBuildFile)))
	stop()
	require.NoError(t, receive(t, result))
	stop, result = f.start(t, 0)
	defer stop()
	_, repeat := openRun(t, f, request)
	reused := nextFrame(t, repeat)
	require.True(t, *reused.Existing)
	require.Equal(t, session.StateDeleted, reused.State)
	require.Equal(t, accepted.Session, reused.Session)
	require.Equal(t, closed, nextFrame(t, repeat))
	require.Equal(t, 1, countCalls(f, providertest.MethodSpawn))
	require.Equal(t, 1, countCalls(f, providertest.MethodExec))
	stop()
	require.NoError(t, receive(t, result))
}

func TestSocketPreparedSpecWithoutEgressIsRefusedBeforeAdmission(t *testing.T) {
	f := newFixture(t)
	req := socketBuildInputs(t)
	req.Egress = nil
	req.Ref = socketBuildRef
	putSocketConfig(t, req, socketBuildFile, `{"image":"base:test"}`)
	f.cfg.PrepareRun = func(ctx context.Context, _ string) (specbuild.Built, error) {
		return specbuild.Prepare(ctx, req, socketImageResolver{})
	}
	stop, result := f.start(t, 0)
	defer stop()
	require.Equal(t, "enforcement_failed", socketQuery(t, f, runFrame).Code)
	require.Empty(t, socketQuery(t, f, `{"v":1,"op":"list"}`).Sessions)
	require.Empty(t, f.b.log())
	require.Zero(t, countCalls(f, providertest.MethodSpawn))
	stop()
	require.NoError(t, receive(t, result))
}

func TestSocketPreparationDeadlineCreatesNoSession(t *testing.T) {
	f := newFixture(t)
	f.cfg.Pool.Spec.Lifecycle.SpawnTimeout.Duration = 25 * time.Millisecond
	f.cfg.PrepareRun = func(ctx context.Context, _ string) (specbuild.Built, error) {
		<-ctx.Done()
		return specbuild.Built{}, ctx.Err()
	}
	stop, result := f.start(t, 0)
	defer stop()
	require.Equal(t, "spawn_timeout", socketQuery(t, f, runFrame).Code)
	require.Empty(t, socketQuery(t, f, `{"v":1,"op":"list"}`).Sessions)
	require.Empty(t, f.b.log())
	require.Zero(t, countCalls(f, providertest.MethodSpawn))
	stop()
	require.NoError(t, receive(t, result))
}

func socketBuildInputs(t *testing.T) specbuild.Request {
	t.Helper()
	source := t.TempDir()
	return specbuild.Request{
		WorkspaceRoot: source, SourceDir: source, Home: t.TempDir(),
		DevcontainerPath: socketBuildFile,
		Egress:           &provider.EgressSpec{Image: testImage},
	}
}

func putSocketConfig(t *testing.T, req specbuild.Request, name, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(req.SourceDir, name), []byte(body), 0o600))
}

type socketImageResolver struct{}

func (socketImageResolver) Resolve(
	_ context.Context, req specbuild.ImageRequest,
) (specbuild.ImageInfo, error) {
	if req.Ref != socketBuildRef || req.Image != "base:test" {
		return specbuild.ImageInfo{}, errors.New("unexpected image request")
	}
	return specbuild.ImageInfo{ID: testImage}, nil
}
