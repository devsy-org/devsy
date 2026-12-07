package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/suite"
)

type WorkerSuite struct {
	suite.Suite
}

func TestWorkerSuite(t *testing.T) {
	suite.Run(t, new(WorkerSuite))
}

func (s *WorkerSuite) TestOfflineEditsThenServe() {
	e := newWorkerEnv(s.T())
	ws, err := e.store.LoadWorker()
	s.Require().NoError(err)
	s.Nil(ws, "no worker state before the first start")

	e.run()
	c, err := e.dial()
	s.Require().NoError(err)
	defer func() { _ = c.Close() }()
	sess, err := c.NewSession()
	s.Require().NoError(err)
	s.Require().Error(sess.Run("echo"), "exit status 3 proves the bridge ran")
	s.Equal(int32(1), e.fc.opens.Load())
}

func (s *WorkerSuite) TestRevokeThroughControlAcknowledgesGeneration() {
	e := newWorkerEnv(s.T())
	e.run()
	c, err := e.dial()
	s.Require().NoError(err)
	defer func() { _ = c.Close() }()
	sess, err := c.NewSession()
	s.Require().NoError(err)
	_, err = sess.StdinPipe()
	s.Require().NoError(err)
	s.Require().NoError(sess.Start("sleep"))

	out := e.must(Mutation{Kind: MutRevokeGrant, GrantID: e.grant.ID})

	s.True(out.ViaWorker)
	p, err := e.store.Load()
	s.Require().NoError(err)
	s.Equal(p.Gateway.Generation, out.Applied, "the worker acknowledges the persisted generation")
	state, err := e.store.LoadWorker()
	s.Require().NoError(err)
	s.Equal(out.Applied, state.AppliedGeneration)
	g, _ := p.FindGrant(e.grant.ID)
	s.True(g.Revoked)
	s.Require().Error(sess.Wait(), "the live session must be closed")
	_, err = e.dial()
	s.Require().Error(err)
}

func (s *WorkerSuite) TestRevokeWorkspaceDoesNotWaitForSlowBackendClose() {
	e := newWorkerEnv(s.T())
	release := make(chan struct{})
	e.fc.closeHook = func() { <-release }
	e.run()
	c, err := e.dial()
	s.Require().NoError(err)
	defer func() { _ = c.Close() }()
	eventually(s.T(), "backend open", func() bool { return e.fc.opens.Load() == 1 })

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err = e.ctl.Mutate(ctx, Mutation{
		Kind: MutRevokeWorkspace, Context: testContext, WorkspaceUID: testUID1,
	})

	s.Require().NoError(err, "the delete hook must not wait for the backend close")
	close(release)
	eventually(s.T(), "backend closed", func() bool { return e.fc.closes.Load() == 1 })
}

func (s *WorkerSuite) TestUnreachableControlNeverFallsBackToOfflineEdit() {
	if runtime.GOOS == testOSWindows {
		s.T().Skip("the control endpoint is a named pipe on Windows")
	}
	e := newWorkerEnv(s.T())
	e.run()
	s.Require().NoError(os.Remove(e.store.ControlPath()))

	_, err := e.ctl.Mutate(
		context.Background(),
		Mutation{Kind: MutRevokeGrant, GrantID: e.grant.ID},
	)
	s.Require().ErrorIs(err, ErrWorkerUnreachable)
	p, err := e.store.Load()
	s.Require().NoError(err)
	g, _ := p.FindGrant(e.grant.ID)
	s.False(g.Revoked, "the policy must not change behind a running worker")
}

func (s *WorkerSuite) TestRestartReloadsPolicyAndKeepsHostKey() {
	e := newWorkerEnv(s.T())
	e.run()
	before, err := e.store.HostKeyInfo()
	s.Require().NoError(err)
	e.must(Mutation{Kind: MutRevokeGrant, GrantID: e.grant.ID})
	e.cancel()
	s.Require().NoError(e.wait())

	e.run()
	after, err := e.store.HostKeyInfo()
	s.Require().NoError(err)
	s.Equal(before, after, "the host key survives a restart")
	_, err = e.dial()
	s.Require().Error(err, "a revocation survives a restart")
}

func (s *WorkerSuite) TestStopPersistsDisabledAndKeepsGrants() {
	e := newWorkerEnv(s.T())
	e.run()
	e.must(Mutation{Kind: MutSetEnabled, Enabled: false})
	s.Require().NoError(e.wait(), "disabling the gateway ends the worker")

	p, err := e.store.Load()
	s.Require().NoError(err)
	s.False(p.Gateway.Enabled)
	g, ok := p.FindGrant(e.grant.ID)
	s.Require().True(ok)
	s.False(g.Revoked)
	w, found := p.FindWorkspace(testContext, testUID1)
	s.Require().True(found)
	s.True(w.Enabled, "per-workspace choices survive a stop")
	state, err := e.store.LoadWorker()
	s.Require().NoError(err)
	s.Equal(WorkerStopped, state.Status)

	worker, err := NewWorker(WorkerOptions{Store: e.store, Backend: e.fc})
	s.Require().NoError(err)
	err = worker.Run(context.Background())
	s.Require().Error(err)
	s.Contains(err.Error(), "disabled", "a restart must not undo an explicit stop")

	e.must(Mutation{Kind: MutSetEnabled, Enabled: true})
	e.run()
	c, err := e.dial()
	s.Require().NoError(err, "an explicit start restores the kept grant")
	_ = c.Close()
}

func (s *WorkerSuite) TestOnlyOneWorkerPerStore() {
	e := newWorkerEnv(s.T())
	e.run()
	second, err := NewWorker(WorkerOptions{Store: e.store, Backend: e.fc})
	s.Require().NoError(err)
	err = second.Run(context.Background())
	s.Require().Error(err)
	s.Contains(err.Error(), "already running")
}

func (s *WorkerSuite) TestBindConflictIsAnErrorNotAScan() {
	e := newWorkerEnv(s.T())
	blocker, err := net.Listen("tcp", e.addr)
	s.Require().NoError(err)
	defer func() { _ = blocker.Close() }()

	w, err := NewWorker(WorkerOptions{Store: e.store, Backend: e.fc})
	s.Require().NoError(err)
	err = w.Run(context.Background())
	s.Require().Error(err)
	state, err := e.store.LoadWorker()
	s.Require().NoError(err)
	s.Equal(WorkerBindFailed, state.Status)
	s.Contains(state.Error, e.addr, "the error names the address that failed")
	p, err := e.store.Load()
	s.Require().NoError(err)
	s.Equal(e.addr, p.Gateway.ListenAddress, "the port is never changed to dodge a conflict")
}

func (s *WorkerSuite) TestControlTransportIsOwnerOnly() {
	if runtime.GOOS == testOSWindows {
		s.T().Skip("mode bits are not meaningful on Windows")
	}
	e := newWorkerEnv(s.T())
	e.run()
	info, err := os.Lstat(e.store.ControlPath())
	s.Require().NoError(err)
	s.Equal(os.ModeSocket, info.Mode().Type())
	s.Equal(os.FileMode(0o600), info.Mode().Perm())
	dir, err := os.Stat(e.store.Dir())
	s.Require().NoError(err)
	s.Equal(os.FileMode(0o700), dir.Mode().Perm())
}

func rawControl(s *WorkerSuite, e *workerEnv, payload []byte) ControlResponse {
	conn, err := e.store.dialControl(context.Background())
	s.Require().NoError(err)
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = conn.Write(payload)
	var resp ControlResponse
	_ = json.NewDecoder(conn).Decode(&resp)

	return resp
}

func (s *WorkerSuite) TestControlRejectsBadRequests() {
	e := newWorkerEnv(s.T())
	e.run()
	p, err := e.store.Load()
	s.Require().NoError(err)

	wrongID, _ := json.Marshal(ControlRequest{Op: OpStatus, GatewayID: strings.Repeat("0", 32)})
	s.False(rawControl(s, e, wrongID).OK)
	unknown, _ := json.Marshal(ControlRequest{Op: "format-disk", GatewayID: p.Gateway.ID})
	s.False(rawControl(s, e, unknown).OK)
	noMutation, _ := json.Marshal(ControlRequest{Op: OpMutate, GatewayID: p.Gateway.ID})
	s.False(rawControl(s, e, noMutation).OK)
	s.False(rawControl(s, e, []byte(strings.Repeat("{", 2*maxControlBytes))).OK)
	s.False(rawControl(s, e, []byte(`{"op":"status","extra":1}`)).OK)
	badKind, _ := json.Marshal(ControlRequest{
		Op: OpMutate, GatewayID: p.Gateway.ID, Mutation: &Mutation{Kind: "drop-everything"},
	})
	s.False(rawControl(s, e, badKind).OK)

	st, err := e.ctl.Status(context.Background())
	s.Require().NoError(err)
	s.NotNil(st.Worker, "bad requests must not disturb the worker")
}

func assertServes(s *WorkerSuite, addr string, e *workerEnv) {
	s.T().Helper()
	e.addr = addr
	eventually(s.T(), "serving on "+addr, func() bool {
		c, err := e.dial()
		if err != nil {
			return false
		}
		_ = c.Close()

		return true
	})
}

func (s *WorkerSuite) TestListenerMoves() {
	e := newWorkerEnv(s.T())
	e.run()
	old := e.addr

	next := freeAddr(s.T())
	out := e.must(Mutation{Kind: MutConfigure, Listen: next})
	s.True(out.ViaWorker)
	assertServes(s, next, e)
	_, err := net.DialTimeout("tcp", old, time.Second)
	s.Require().Error(err, "the old endpoint is closed")
	p, err := e.store.Load()
	s.Require().NoError(err)
	s.Equal(next, p.Gateway.ListenAddress)
	s.Equal(p.Gateway.Generation, out.Applied)

	wild := fmt.Sprintf("0.0.0.0:%d", portOf(next))
	e.must(Mutation{Kind: MutConfigure, Listen: wild})
	assertServes(s, next, e)
	p, err = e.store.Load()
	s.Require().NoError(err)
	s.Equal(wild, p.Gateway.ListenAddress, "a same-port move to a wildcard succeeds")
}

func (s *WorkerSuite) TestFailedListenerMoveKeepsOldEndpointAndPolicy() {
	e := newWorkerEnv(s.T())
	e.run()
	taken := freeAddr(s.T())
	blocker, err := net.Listen("tcp", taken)
	s.Require().NoError(err)
	defer func() { _ = blocker.Close() }()

	_, err = e.ctl.Mutate(context.Background(), Mutation{Kind: MutConfigure, Listen: taken})
	s.Require().Error(err)
	assertServes(s, e.addr, e)
	p, err := e.store.Load()
	s.Require().NoError(err)
	s.Equal(e.addr, p.Gateway.ListenAddress)
}

func (s *WorkerSuite) TestReconcileRevokesDeletedWorkspaceAndKeepsRename() {
	e := newWorkerEnv(s.T())
	e.run()
	c, err := e.dial()
	s.Require().NoError(err)
	defer func() { _ = c.Close() }()
	sess, err := c.NewSession()
	s.Require().NoError(err)
	_, err = sess.StdinPipe()
	s.Require().NoError(err)
	s.Require().NoError(sess.Start("sleep"))

	e.res.set(testContext, testUID1, "renamed")
	eventually(s.T(), "display id refreshed", func() bool {
		p, err := e.store.Load()
		if err != nil {
			return false
		}
		g, _ := p.FindGrant(e.grant.ID)

		return g.WorkspaceID == "renamed"
	})
	s.Equal(1, len(mustConnections(s.T(), e)), "a rename keeps the session and the grant")

	e.res.remove(testContext, testUID1)
	eventually(s.T(), "grant revoked after deletion", func() bool {
		p, err := e.store.Load()
		if err != nil {
			return false
		}
		g, _ := p.FindGrant(e.grant.ID)

		return g.Revoked
	})
	s.Require().Error(sess.Wait(), "the session of a deleted workspace is closed")
	_, err = e.dial()
	s.Require().Error(err)
}

func mustConnections(t testing.TB, e *workerEnv) []ConnInfo {
	t.Helper()
	conns, err := e.ctl.Connections(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	return conns
}

func (s *WorkerSuite) TestSessionsAndDisconnectThroughControl() {
	e := newWorkerEnv(s.T())
	e.run()
	c, err := e.dial()
	s.Require().NoError(err)
	defer func() { _ = c.Close() }()
	var conns []ConnInfo
	eventually(s.T(), "connection listed", func() bool {
		conns = mustConnections(s.T(), e)

		return len(conns) == 1
	})
	s.Equal(e.grant.ID, conns[0].GrantID)
	s.Require().Error(e.ctl.Disconnect(context.Background(), "c-nope"))
	s.Require().NoError(e.ctl.Disconnect(context.Background(), conns[0].ID))
	eventually(s.T(), "connection gone", func() bool { return len(mustConnections(s.T(), e)) == 0 })
	g, _ := e.store.Load()
	cur, _ := g.FindGrant(e.grant.ID)
	s.False(cur.Revoked, "disconnect closes the transport only")
}

func (s *WorkerSuite) TestStaleProcessRefNeverKillsUnrelatedProcess() {
	if runtime.GOOS == testOSWindows {
		s.T().Skip("uses a Unix process group reference")
	}
	e := newWorkerEnv(s.T())
	victim := exec.Command("sleep", "30")
	s.Require().NoError(victim.Start())
	defer func() {
		_ = victim.Process.Kill()
		_ = victim.Wait()
	}()
	s.Require().NoError(e.store.SaveWorker(WorkerState{
		GatewayID: "x", Status: WorkerListening,
		Process: command.ProcessRef{
			PID: victim.Process.Pid, TreeKind: command.ProcessTreeUnixGroup,
			TreeID: fmt.Sprint(victim.Process.Pid), Identity: "stale-identity",
		},
	}))

	e.ctl.abortLaunch()

	s.Require().
		NoError(victim.Process.Signal(syscall.Signal(0)), "the unrelated process still runs")
}

// TestHelperWorker is the worker body for the subprocess lifecycle test. It
// does nothing in a normal test run.
func TestHelperWorker(t *testing.T) {
	dir := os.Getenv("GATEWAY_HELPER_DIR")
	if dir == "" {
		t.Skip("subprocess helper")
	}
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	w, err := NewWorker(WorkerOptions{Store: store, Backend: newFakeContainer(t)})
	if err != nil {
		t.Fatal(err)
	}
	if err := runUntilSignal(w); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runUntilSignal(w *Worker) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return w.Run(ctx)
}

func (s *WorkerSuite) TestStartStopLifecycleWithRealWorkerProcess() {
	if runtime.GOOS == testOSWindows {
		s.T().Skip("process lifecycle is covered on Unix here")
	}
	home, err := os.MkdirTemp("", "gh")
	s.Require().NoError(err)
	defer func() { _ = os.RemoveAll(home) }()
	s.T().Setenv(config.EnvHome, home)
	config.ResetPathManager()
	defer config.ResetPathManager()

	e := newWorkerEnv(s.T())
	opts := StartOptions{
		Executable: os.Args[0],
		Args:       []string{"-test.run=^TestHelperWorker$"},
		Env:        append(os.Environ(), "GATEWAY_HELPER_DIR="+e.store.Dir()),
		Timeout:    20 * time.Second,
	}
	ctx := context.Background()

	info, err := e.ctl.Start(ctx, opts)
	s.Require().NoError(err)
	s.Equal(WorkerListening, info.Status)
	s.NotEmpty(info.LaunchID)
	again, err := e.ctl.Start(ctx, opts)
	s.Require().NoError(err, "starting twice is harmless")
	s.Equal(info.LaunchID, again.LaunchID, "the second start reuses the running worker")
	c, err := e.dial()
	s.Require().NoError(err)
	_ = c.Close()

	s.Require().NoError(e.ctl.Stop(ctx, 10*time.Second))
	st, err := e.ctl.Status(ctx)
	s.Require().NoError(err)
	s.False(st.Alive)
	s.False(st.Policy.Gateway.Enabled)
	s.Len(st.Policy.Grants, 1, "stop keeps grants")
	s.Require().NoError(e.ctl.Stop(ctx, 10*time.Second), "stopping twice is harmless")
	_, err = e.dial()
	s.Require().Error(err)

	restarted, err := e.ctl.Start(ctx, opts)
	s.Require().NoError(err)
	s.NotEqual(info.LaunchID, restarted.LaunchID)
	s.Require().NoError(e.ctl.Stop(ctx, 10*time.Second))
}

func (s *WorkerSuite) TestStartReportsBindFailure() {
	if runtime.GOOS == testOSWindows {
		s.T().Skip("process lifecycle is covered on Unix here")
	}
	home, err := os.MkdirTemp("", "gh")
	s.Require().NoError(err)
	defer func() { _ = os.RemoveAll(home) }()
	s.T().Setenv(config.EnvHome, home)
	config.ResetPathManager()
	defer config.ResetPathManager()

	e := newWorkerEnv(s.T())
	blocker, err := net.Listen("tcp", e.addr)
	s.Require().NoError(err)
	defer func() { _ = blocker.Close() }()

	_, err = e.ctl.Start(context.Background(), StartOptions{
		Executable: os.Args[0],
		Args:       []string{"-test.run=^TestHelperWorker$"},
		Env:        append(os.Environ(), "GATEWAY_HELPER_DIR="+e.store.Dir()),
		Timeout:    20 * time.Second,
	})
	s.Require().Error(err)
	s.Contains(err.Error(), "bind")
}

type ListenerSlotSuite struct {
	suite.Suite
}

func TestListenerSlotSuite(t *testing.T) {
	suite.Run(t, new(ListenerSlotSuite))
}

type stubListener struct {
	net.Listener
	closed bool
}

func (l *stubListener) Close() error { l.closed = true; return nil }

func newStubSlot(fail map[string]error) (*listenerSlot, *[]string) {
	var log []string
	slot := newListenerSlot(func(net.Listener) {})
	slot.listen = func(addr string) (net.Listener, error) {
		log = append(log, addr)
		if err := fail[addr]; err != nil {
			return nil, err
		}

		return &stubListener{}, nil
	}

	return slot, &log
}

func (s *ListenerSlotSuite) TestOverlap() {
	s.True(overlaps(testLoopAddr, testWildAddr))
	s.True(overlaps(testWildAddr, testLoopAddr))
	s.True(overlaps(testLoopAddr, testLoopAddr))
	s.False(overlaps(testLoopAddr, "127.0.0.1:3001"))
	s.False(overlaps(testLoopAddr, "192.168.1.5:3000"))
	s.False(overlaps("garbage", testLoopAddr))
}

func (s *ListenerSlotSuite) TestDisjointMoveBindsBeforeCommitAndClosesOldAfter() {
	slot, calls := newStubSlot(nil)
	s.Require().NoError(slot.Bind(testLoopAddr))
	old := slot.ln.(*stubListener)

	err := slot.Replace("127.0.0.1:3001", func() error {
		s.False(old.closed, "the old listener stays open until the commit succeeded")

		return nil
	})
	s.Require().NoError(err)
	s.True(old.closed)
	s.Equal("127.0.0.1:3001", slot.Addr())
	s.Equal([]string{testLoopAddr, "127.0.0.1:3001"}, *calls)
}

func (s *ListenerSlotSuite) TestDisjointCommitFailureKeepsOld() {
	slot, _ := newStubSlot(nil)
	s.Require().NoError(slot.Bind(testLoopAddr))
	old := slot.ln.(*stubListener)
	boom := errors.New("persist failed")

	err := slot.Replace("127.0.0.1:3001", func() error { return boom })
	s.Require().ErrorIs(err, boom)
	s.False(old.closed)
	s.Equal(testLoopAddr, slot.Addr())
}

func (s *ListenerSlotSuite) TestOverlappingMoveRollsBackOnBindFailure() {
	slot, calls := newStubSlot(map[string]error{testWildAddr: errors.New("in use")})
	s.Require().NoError(slot.Bind(testLoopAddr))

	err := slot.Replace(testWildAddr, func() error { return nil })
	s.Require().Error(err)
	s.Equal(testLoopAddr, slot.Addr(), "the old endpoint is restored")
	s.Equal([]string{testLoopAddr, testWildAddr, testLoopAddr}, *calls)
}

func (s *ListenerSlotSuite) TestOverlappingMoveReportsBothErrorsWhenRollbackFails() {
	slot, calls := newStubSlot(nil)
	s.Require().NoError(slot.Bind(testLoopAddr))
	newErr, oldErr := errors.New("new in use"), errors.New("old in use")
	slot.listen = func(addr string) (net.Listener, error) {
		*calls = append(*calls, addr)
		if addr == testWildAddr {
			return nil, newErr
		}

		return nil, oldErr
	}

	err := slot.Replace(testWildAddr, func() error { return nil })
	s.Require().ErrorIs(err, newErr)
	s.Require().ErrorIs(err, oldErr)
	s.Empty(slot.Addr(), "an accurate stopped state, not a stale address")
}
