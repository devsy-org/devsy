//go:build linux || darwin

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/devsy-org/devsy/internal/pool/specbuild"
	"github.com/stretchr/testify/require"
)

const testAgent = "agent"

const runFrame = `{"v":1,"op":"run","request_id":"work","agent":{"argv":["agent"]}}`

func TestSocketRunDurableReplay(t *testing.T) {
	f := newFixture(t)
	f.b.QueueExec(provider.ExecResult{ExitCode: 7, Stdout: []byte("tail")}, nil)
	stop, result := f.start(t, 0)
	_, first := openRun(t, f, runFrame)
	accepted := nextFrame(t, first)
	require.Equal(t, frameAccepted, accepted.Type)
	require.False(t, *accepted.Existing)
	for _, state := range []session.State{
		session.StateSpawning, session.StateReady, session.StateBusy, session.StateReclaiming,
	} {
		got := nextFrame(t, first)
		require.Equal(t, state, got.State)
		require.Equal(t, accepted.Session, got.Session)
	}
	require.Equal(t, []byte("tail"), nextFrame(t, first).Data)
	closed := readExit(t, first)
	require.Equal(t, float64(7), closed.Code)
	require.Equal(t, closed.Session, accepted.Session)
	require.Equal(t, f.layout.AuditDir(), closed.Audit)
	stop()
	require.NoError(t, receive(t, result))

	stop, result = f.start(t, 0)
	defer stop()
	_, repeated := openRun(t, f, runFrame)
	reused := nextFrame(t, repeated)
	require.Equal(t, accepted.Session, reused.Session)
	require.True(t, *reused.Existing)
	require.Equal(t, session.StateDeleted, reused.State)
	require.Equal(t, closed, nextFrame(t, repeated))
	require.Equal(t, 1, countCalls(f, providertest.MethodSpawn))
	require.Equal(t, 1, countCalls(f, providertest.MethodExec))
	stop()
	require.NoError(t, receive(t, result))
}

func TestSocketPreparedRunTTLReclaimsAndReplays(t *testing.T) {
	f := newFixture(t)
	usePreparedTTLRun(t, &f)
	lifecycle := &f.cfg.Pool.Spec.Lifecycle
	lifecycle.TTL.Duration = time.Second
	lifecycle.JobTimeout.Duration = lifecycle.TTL.Duration
	lifecycle.SpawnTimeout.Duration = lifecycle.TTL.Duration
	lifecycle.IdleTimeout.Duration = lifecycle.TTL.Duration
	jobEnded := make(chan error, 1)
	f.b.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodExec {
			<-ctx.Done()
			jobEnded <- ctx.Err()
		}
	})
	stop, result := f.start(t, 0)
	defer stop()
	const run = `{"v":1,"op":"run","request_id":"work","ref":"feature-test","agent":{"argv":["agent"]}}`
	_, first := openRun(t, f, run)
	id := nextFrame(t, first).Session
	require.NotEmpty(t, id)
	closed := readExit(t, first)
	require.Equal(t, id, closed.Session)
	require.Equal(t, string(engine.EndTTL), closed.Reason)
	require.Equal(t, float64(1), closed.Code)
	require.ErrorIs(t, receive(t, jobEnded), context.DeadlineExceeded)
	require.Empty(t, f.b.Snapshot())
	require.Equal(t, []string{"open:" + id, "reclaim:" + id, "close:" + id}, f.b.log())

	stop()
	require.NoError(t, receive(t, result))
	stop, result = f.start(t, 0)
	defer stop()
	_, replay := openRun(t, f, run)
	reused := nextFrame(t, replay)
	require.True(t, *reused.Existing)
	require.Equal(t, session.StateDeleted, reused.State)
	require.Equal(t, closed, readExit(t, replay))
	require.Equal(t, 1, countCalls(f, providertest.MethodSpawn))
	require.Equal(t, 1, countCalls(f, providertest.MethodExec))
	require.Equal(t, []string{string(engine.EndTTL)}, f.endReasons(t)[id])
	stop()
	require.NoError(t, receive(t, result))
}

func usePreparedTTLRun(t *testing.T, f *fixture) {
	t.Helper()
	req := socketBuildInputs(t)
	putSocketConfig(t, req, socketBuildFile, `{"image":"base:test"}`)
	f.cfg.SpawnSpec = nil
	f.cfg.PrepareRun = func(ctx context.Context, ref string) (specbuild.Built, error) {
		input := req
		input.Ref = ref
		return specbuild.Prepare(ctx, input, socketImageResolver{})
	}
}

func TestSocketReplayRecordWithoutExitCode(t *testing.T) {
	f := newFixture(t)
	id := f.busyRecord(t)
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	store, err := session.OpenStore(
		f.layout.SessionsDir(),
		testPool,
		lock,
		session.Limits{MaxConcurrent: 2},
	)
	require.NoError(t, err)
	legacy, err := store.RecordEnd(id, string(engine.EndCompleted))
	require.NoError(t, err)
	require.Nil(t, legacy.ExitCode)
	require.NoError(t, store.Close())
	require.NoError(t, lock.Release())

	stop, result := f.start(t, 0)
	defer stop()
	_, frames := openRun(
		t,
		f,
		`{"v":1,"op":"run","request_id":"abandoned","agent":{"argv":["agent"]}}`,
	)
	accepted := nextFrame(t, frames)
	require.True(t, *accepted.Existing)
	require.Equal(t, id, accepted.Session)
	require.Equal(t, float64(1), readExit(t, frames).Code)
	require.Zero(t, countCalls(f, providertest.MethodExec))
	stop()
	require.NoError(t, receive(t, result))
}

func TestSocketDisconnectInterruptsOnlyOwner(t *testing.T) {
	f := newFixture(t)
	started := make(chan context.Context, 1)
	f.b.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodExec {
			started <- ctx
			<-ctx.Done()
		}
	})
	stop, result := f.start(t, 0)
	defer stop()
	owner, ownerFrames := openRun(t, f, runFrame)
	accepted := nextFrame(t, ownerFrames)
	job := receive(t, started)
	departing, departureFrames := openRun(t, f, runFrame)
	require.True(t, *nextFrame(t, departureFrames).Existing)
	require.NoError(t, departing.(*net.UnixConn).CloseWrite())
	for {
		var drained frame
		err := departureFrames.Decode(&drained)
		if err != nil {
			require.ErrorIs(t, err, io.EOF)
			break
		}
	}
	require.NoError(t, job.Err())
	follower, followerFrames := openRun(t, f, runFrame)
	defer func() { _ = follower.Close() }()
	require.True(t, *nextFrame(t, followerFrames).Existing)
	require.NoError(t, owner.Close())
	closed := readExit(t, followerFrames)
	require.Equal(t, accepted.Session, closed.Session)
	require.Equal(t, string(engine.EndInterrupted), closed.Reason)
	require.Equal(t, float64(130), closed.Code)

	_, replay := openRun(t, f, runFrame)
	require.True(t, *nextFrame(t, replay).Existing)
	require.Equal(t, closed, nextFrame(t, replay))
	require.Equal(t, 1, countCalls(f, providertest.MethodSpawn))
	require.Equal(t, []string{string(engine.EndInterrupted)}, f.endReasons(t)[closed.Session])
	stop()
	require.NoError(t, receive(t, result))
}

type execCapture struct {
	Backend
	calls chan provider.ExecRequest
}

func (c execCapture) Exec(
	ctx context.Context, pool, id string, req provider.ExecRequest,
) (provider.ExecResult, error) {
	c.calls <- req
	return c.Backend.Exec(ctx, pool, id, req)
}

func TestSocketRunPromptTimeoutAndGeneratedID(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(t.TempDir(), "prompt")
	require.NoError(t, os.WriteFile(path, []byte("prompt bytes"), 0o600))
	calls := make(chan provider.ExecRequest, 1)
	f.cfg.NewBackend = func(*session.Lock, *channel.Hub) Backend {
		return execCapture{f.b, calls}
	}
	f.b.QueueExec(provider.ExecResult{TimedOut: true}, nil)
	stop, result := f.start(t, 0)
	defer stop()
	_, frames := openRun(t, f, fmt.Sprintf(
		`{"v":1,"op":"run","agent":{"argv":["agent"]},"prompt_file":%q}`, path))
	accepted := nextFrame(t, frames)
	require.NotEmpty(t, accepted.Key)
	closed := readExit(t, frames)
	require.Equal(t, float64(124), closed.Code)
	require.Equal(t, string(engine.EndJobTimeout), closed.Reason)
	req := receive(t, calls)
	require.Equal(t, []string{testAgent}, req.Argv)
	require.Empty(t, req.Env)
	require.Equal(t, []byte("prompt bytes"), req.Stdin)
	require.Equal(t, [][]byte{req.Stdin}, f.b.ExecInputs())
	stop()
	require.NoError(t, receive(t, result))
}

func TestSocketReservedEnvCreatesNoSession(t *testing.T) {
	f := newFixture(t)
	stop, result := f.start(t, 0)
	defer stop()
	const envCanary = "private-env-canary"
	for _, name := range []string{
		"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy",
		"ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy", "DEVSY_X",
		"FTP_PROXY", "ftp_proxy", "Http_Proxy", "devsy_x", "BAD NAME", "A=B", "BAD\x00NAME",
	} {
		raw, err := json.Marshal(request{V: 1, Op: opRun, Agent: agentCommand{
			Argv: []string{testAgent}, Env: map[string]string{name: envCanary},
		}})
		require.NoError(t, err)
		got := socketQuery(t, f, string(raw))
		require.Equal(t, frameError, got.Type)
		require.Equal(t, "invalid_request", got.Code)
		require.NotContains(t, got.Message, envCanary)
		switch name {
		case "BAD NAME", "A=B", "BAD\x00NAME":
			require.Equal(t, errEnv.Error(), got.Message)
		default:
			require.Equal(t, errReservedEnv.Error(), got.Message)
		}
	}
	require.Empty(t, socketQuery(t, f, `{"v":1,"op":"list"}`).Sessions)
	require.Empty(t, f.endReasons(t))
	require.Zero(t, countCalls(f, providertest.MethodSpawn))
	stop()
	require.NoError(t, receive(t, result))
}

func TestWireOutputKeepsLastMiBIn32KiBChunks(t *testing.T) {
	for _, stream := range []string{"stdout", "stderr"} {
		h := history{changed: make(chan struct{})}
		tail := bytes.Repeat([]byte{42}, 1<<20)
		h.output(stream, append([]byte("discard"), tail...))
		require.Len(t, h.frames, 32)
		var got []byte
		for _, f := range h.frames {
			require.Equal(t, stream, f.Type)
			require.Len(t, f.Data, 32<<10)
			got = append(got, f.Data...)
		}
		require.Equal(t, tail, got)
	}
}

func openRun(t *testing.T, f fixture, raw string) (net.Conn, *json.Decoder) {
	t.Helper()
	conn := f.connect(t)
	require.NoError(t, conn.SetDeadline(time.Now().Add(testWait)))
	_, err := fmt.Fprintln(conn, raw)
	require.NoError(t, err)
	return conn, json.NewDecoder(conn)
}

func readExit(t *testing.T, dec *json.Decoder) frame {
	t.Helper()
	for {
		f := nextFrame(t, dec)
		if f.terminal() {
			require.Equal(t, frameExit, f.Type, "%+v", f)
			require.ErrorIs(t, dec.Decode(&frame{}), io.EOF)
			return f
		}
	}
}

func countCalls(f fixture, want providertest.Method) int {
	var n int
	for _, c := range f.b.Calls() {
		if c.Method == want {
			n++
		}
	}
	return n
}

func TestSocketOwnerHalfCloseInterruptsTheRun(t *testing.T) {
	f := newFixture(t)
	started := make(chan context.Context, 1)
	f.b.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodExec {
			started <- ctx
			<-ctx.Done()
		}
	})
	stop, result := f.start(t, 0)
	defer stop()
	owner, ownerFrames := openRun(t, f, runFrame)
	accepted := nextFrame(t, ownerFrames)
	job := receive(t, started)
	follower, followerFrames := openRun(t, f, runFrame)
	defer func() { _ = follower.Close() }()
	require.True(t, *nextFrame(t, followerFrames).Existing)
	defer func() { _ = owner.Close() }()

	require.NoError(t, owner.(*net.UnixConn).CloseWrite())
	closed := readExit(t, followerFrames)
	require.Equal(t, accepted.Session, closed.Session)
	require.Equal(t, string(engine.EndInterrupted), closed.Reason)
	require.Equal(t, float64(130), closed.Code)
	require.Error(t, job.Err(), "the half-closed owner cancelled the job")
	require.Equal(t, []string{string(engine.EndInterrupted)}, f.endReasons(t)[closed.Session])
	stop()
	require.NoError(t, receive(t, result))
}
