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
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/suite"
	"golang.org/x/crypto/ssh"
)

// helperWorkerRunArg selects TestHelperWorker in the re-executed test binary.
const helperWorkerRunArg = "-test.run=^TestHelperWorker$"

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
	var exit *ssh.ExitError
	s.Require().ErrorAs(sess.Run("echo"), &exit, "the command must finish with an exit status")
	s.Equal(3, exit.ExitStatus(), "exit status 3 proves the bridge ran the command")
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
	var releaseOnce sync.Once
	releaseHook := func() { releaseOnce.Do(func() { close(release) }) }
	e.fc.setCloseHook(func() { <-release })
	e.run()
	// Registered after run, so it runs before the worker cleanup waits for
	// shutdown: a failed assertion cannot leave the backend close blocked.
	s.T().Cleanup(releaseHook)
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
	releaseHook()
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
	// An oversized payload may be refused before it is fully sent.
	_, _ = conn.Write(payload)
	var resp ControlResponse
	s.Require().NoError(json.NewDecoder(conn).Decode(&resp),
		"the server must answer with a refusal, not close without a reply")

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
	unknownField := fmt.Sprintf(`{"op":"status","gatewayId":%q,"extra":1}`, p.Gateway.ID)
	s.False(rawControl(s, e, []byte(unknownField)).OK, "the extra field is the only fault")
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

func (s *WorkerSuite) TestReconcileDropsAccessRecordOfDeletedWorkspaceWithRevokedGrants() {
	e := newWorkerEnv(s.T())
	e.run()
	e.must(Mutation{Kind: MutRevokeGrant, GrantID: e.grant.ID})
	p, err := e.store.Load()
	s.Require().NoError(err)
	_, ok := p.FindWorkspace(testContext, testUID1)
	s.Require().True(ok, "the access record outlives its revoked grants")

	e.res.remove(testContext, testUID1)
	eventually(s.T(), "access record dropped after deletion", func() bool {
		p, err := e.store.Load()
		if err != nil {
			return false
		}
		_, ok := p.FindWorkspace(testContext, testUID1)

		return !ok
	})
}

func (s *WorkerSuite) TestReconcileWritesNothingWhenDisplayIDsAreCurrent() {
	e := newWorkerEnv(s.T())
	e.reconcileEvery = time.Hour
	e.run()
	eventually(s.T(), "worker state published", func() bool {
		st, err := e.store.LoadWorker()

		return err == nil && st != nil
	})

	assertQuiet := func(msg string) {
		path := e.store.path(workerFileName)
		marker := time.Unix(946684800, 0)
		s.Require().NoError(os.Chtimes(path, marker, marker))
		e.worker.reconcile(context.Background())
		after, err := os.Stat(path)
		s.Require().NoError(err)
		s.True(after.ModTime().Equal(marker), msg)
	}

	assertQuiet("a live grant with a current name needs no write")
	e.must(Mutation{Kind: MutRevokeGrant, GrantID: e.grant.ID})
	assertQuiet("an access record with only revoked grants needs no write")
}

func (s *WorkerSuite) TestReconcileRenamesRevokedGrants() {
	e := newWorkerEnv(s.T())
	e.reconcileEvery = time.Hour
	e.run()
	e.must(Mutation{Kind: MutRevokeGrant, GrantID: e.grant.ID})
	e.res.set(testContext, testUID1, "renamed")

	e.worker.reconcile(context.Background())

	p, err := e.store.Load()
	s.Require().NoError(err)
	g, ok := p.FindGrant(e.grant.ID)
	s.Require().True(ok)
	s.Equal("renamed", g.WorkspaceID)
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
		GatewayID: e.ctl.gatewayID(), Status: WorkerListening,
		Process: command.ProcessRef{
			PID: victim.Process.Pid, TreeKind: command.ProcessTreeUnixGroup,
			TreeID: fmt.Sprint(victim.Process.Pid), Identity: "stale-identity",
		},
	}))

	_ = e.ctl.terminateOwned()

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
	s.useTempHome()
	e := newWorkerEnv(s.T())
	s.teardownWorker(e)
	opts := StartOptions{
		Executable: os.Args[0],
		Args:       []string{helperWorkerRunArg},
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
	s.useTempHome()
	e := newWorkerEnv(s.T())
	s.teardownWorker(e)
	blocker, err := net.Listen("tcp", e.addr)
	s.Require().NoError(err)
	defer func() { _ = blocker.Close() }()

	_, err = e.ctl.Start(context.Background(), StartOptions{
		Executable: os.Args[0],
		Args:       []string{helperWorkerRunArg},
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

func (s *WorkerSuite) TestStopTerminatesVerifiedWorkerWhenControlSocketIsGone() {
	if runtime.GOOS == testOSWindows {
		s.T().Skip("the control endpoint is a named pipe on Windows")
	}
	s.useTempHome()
	e := newWorkerEnv(s.T())
	opts := StartOptions{
		Executable: os.Args[0],
		Args:       []string{helperWorkerRunArg},
		Env:        append(os.Environ(), "GATEWAY_HELPER_DIR="+e.store.Dir()),
		Timeout:    20 * time.Second,
	}
	ctx := context.Background()
	s.teardownWorker(e)
	_, err := e.ctl.Start(ctx, opts)
	s.Require().NoError(err)
	s.Require().NoError(os.Remove(e.store.ControlPath()))

	s.Require().NoError(e.ctl.Stop(ctx, 10*time.Second))

	st, err := e.ctl.Status(ctx)
	s.Require().NoError(err)
	s.False(st.Alive, "the worker holding the lock was terminated")
	s.False(st.Policy.Gateway.Enabled, "enabled=false is persisted once the lock is free")
	s.Len(st.Policy.Grants, 1, "stop keeps grants")
	_, err = e.dial()
	s.Require().Error(err, "the listener is closed")
}

func (s *WorkerSuite) TestStopReportsListenerActiveWhenWorkerCannotBeVerified() {
	if runtime.GOOS == testOSWindows {
		s.T().Skip("the control endpoint is a named pipe on Windows")
	}
	e := newWorkerEnv(s.T())
	e.run() // in-process: no launcher saved a process reference
	s.Require().NoError(os.Remove(e.store.ControlPath()))

	err := e.ctl.Stop(context.Background(), 300*time.Millisecond)

	s.Require().ErrorIs(err, ErrWorkerUnreachable)
	s.Contains(err.Error(), "may still be active")
	c, err := e.dial()
	s.Require().NoError(err, "nothing was terminated")
	_ = c.Close()
	p, err := e.store.Load()
	s.Require().NoError(err)
	s.True(p.Gateway.Enabled)
}

func (s *WorkerSuite) TestStopUnreachableLeavesReplacementRunning() {
	if runtime.GOOS == testOSWindows {
		s.T().Skip("the unreachable control socket scenario requires Unix")
	}
	s.useTempHome()
	e := newWorkerEnv(s.T())
	s.teardownWorker(e)
	s.T().Setenv("GATEWAY_HELPER_DIR", e.store.Dir())
	ctx := context.Background()
	unlock, err := e.ctl.holdWorkerLock()
	s.Require().NoError(err)
	defer unlock()
	const oldLaunch = "unreachable"
	s.Require().NoError(e.store.SaveWorker(WorkerState{
		GatewayID: e.ctl.gatewayID(), LaunchID: oldLaunch, Status: WorkerListening,
	}))
	e.ctl.beforeForceStop = func() {
		// The unreachable worker exits and Start launches its replacement.
		unlock()
		info, err := e.ctl.Start(ctx, StartOptions{
			Executable: os.Args[0],
			Args:       []string{helperWorkerRunArg},
		})
		s.Require().NoError(err)
		s.Require().NotEqual(oldLaunch, info.LaunchID)
	}

	s.Require().NoError(e.ctl.Stop(ctx, defaultStopTimeout))
	st, err := e.ctl.Status(ctx)
	s.Require().NoError(err)
	s.True(st.Alive, "the replacement must survive the earlier Stop")
	s.True(st.Policy.Gateway.Enabled, "the earlier Stop must not disable the gateway")
}

func (s *WorkerSuite) TestWorkerStartsAfterAShortLockProbe() {
	e := newWorkerEnv(s.T())
	unlock, err := e.ctl.holdWorkerLock()
	s.Require().NoError(err)
	time.AfterFunc(200*time.Millisecond, unlock)

	e.run()

	alive, err := e.ctl.workerAlive()
	s.Require().NoError(err)
	s.True(alive)
}

func (s *WorkerSuite) TestWorkerReportsLaunchIDFromEnvironment() {
	s.T().Setenv(LaunchIDEnv, "launch-from-env")
	e := newWorkerEnv(s.T())
	e.run()

	st, err := e.ctl.Status(context.Background())
	s.Require().NoError(err)
	s.Require().NotNil(st.Worker)
	s.Equal("launch-from-env", st.Worker.LaunchID, "no saved state is read, so no stale ID")
}

func (s *WorkerSuite) TestReconcileKeepsGrantWhenLookupFails() {
	e := newWorkerEnv(s.T())
	e.res.fail(errors.New("read workspace config: input/output error"))
	e.run()
	start := e.res.lookupCount()
	eventually(s.T(), "several failed lookups", func() bool {
		return e.res.lookupCount() >= start+3
	})

	p, err := e.store.Load()
	s.Require().NoError(err)
	g, _ := p.FindGrant(e.grant.ID)
	s.False(g.Revoked, "an unreadable record does not prove the workspace is gone")
	_, ok := p.FindWorkspace(testContext, testUID1)
	s.True(ok)
}

func (s *WorkerSuite) TestReconcileReadsPolicyUnderWorkerLock() {
	e := newWorkerEnv(s.T())
	e.reconcileEvery = time.Hour
	e.run()
	w := e.worker

	w.mu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.syncFromDisk()
	}()
	// A control mutation commits while the reconcile pass waits for the lock.
	time.Sleep(100 * time.Millisecond)
	next, err := e.store.Update(context.Background(), func(p *Policy) (bool, error) {
		return p.Configure("", "later.example.net") == nil, nil
	})
	w.mu.Unlock()
	s.Require().NoError(err)
	<-done

	w.mu.Lock()
	defer w.mu.Unlock()
	s.Equal(next.Gateway.Generation, w.policy.Gateway.Generation,
		"the policy is read after the lock is taken, never before")
}

func (s *WorkerSuite) TestShutdownWaitsForReconcileBeforeReleasingWorkerLock() {
	e := newWorkerEnv(s.T())
	release := e.res.blockLookups()
	s.T().Cleanup(release)
	e.run()
	// Worker cleanup is registered by run and waits for lookups, so release
	// must run before it.
	s.T().Cleanup(release)
	eventually(s.T(), "lookup in flight", func() bool { return e.res.lookupCount() > 0 })

	e.cancel()
	time.Sleep(200 * time.Millisecond)
	alive, err := e.ctl.workerAlive()
	s.Require().NoError(err)
	s.True(alive, "the lock is held while a lookup is still running")

	release()
	s.Require().NoError(e.wait())
	alive, err = e.ctl.workerAlive()
	s.Require().NoError(err)
	s.False(alive)
}

// A worker whose context ended while a lookup is slow is already leaving, so
// it must refuse changes at once instead of letting a Start trust it.
func (s *WorkerSuite) TestWorkerRefusesMutationsWhileShutdownWaitsForALookup() {
	e := newWorkerEnv(s.T())
	release := e.res.blockLookups()
	s.T().Cleanup(release)
	e.run()
	s.T().Cleanup(release)
	eventually(s.T(), "lookup in flight", func() bool { return e.res.lookupCount() > 0 })

	e.cancel()

	s.Eventually(func() bool {
		_, _, err := e.worker.Mutate(context.Background(), setEnabled(true))

		return errors.Is(err, ErrWorkerStopping)
	}, 3*time.Second, 10*time.Millisecond, "the leaving worker must refuse mutations")
}

// teardownWorker stops a launched helper even when an assertion fails, and
// waits for it before the directories it uses are removed. Register it after
// the fixtures it depends on: cleanups run last in, first out.
func setEnabled(enabled bool) Mutation { return Mutation{Kind: MutSetEnabled, Enabled: enabled} }

func waitReturns(ctx context.Context, w *Worker, within time.Duration) bool {
	done := make(chan struct{})
	go func() {
		w.wait(ctx)
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(within):
		return false
	}
}

func (s *WorkerSuite) TestEnableBeforeShutdownCancelsThePendingStop() {
	e := newWorkerEnv(s.T())
	w := s.startManual(e)
	ctx := context.Background()
	_, _, err := w.Mutate(ctx, setEnabled(false))
	s.Require().NoError(err)
	_, _, err = w.Mutate(ctx, setEnabled(true))
	s.Require().NoError(err, "no shutdown has begun, so the change is accepted")

	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.False(waitReturns(waitCtx, w, 300*time.Millisecond), "the worker must keep serving")

	_, _, err = w.Mutate(ctx, setEnabled(false))
	s.Require().NoError(err)
	s.Eventually(func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()

		return w.closing
	}, 5*time.Second, 10*time.Millisecond, "a later stop still ends the worker")
}

func (s *WorkerSuite) TestMutationAfterShutdownBeganIsRefused() {
	e := newWorkerEnv(s.T())
	w := s.startManual(e)
	ctx := context.Background()
	_, _, err := w.Mutate(ctx, setEnabled(false))
	s.Require().NoError(err)
	s.Require().True(waitReturns(ctx, w, 5*time.Second))

	_, _, err = w.Mutate(ctx, setEnabled(true))
	s.Require().ErrorIs(err, ErrWorkerStopping)
	p, err := e.store.Load()
	s.Require().NoError(err)
	s.False(p.Gateway.Enabled, "a refused change must not reach the policy file")
}

func (s *WorkerSuite) TestControllerEditsTheFileWhenTheWorkerRefusesBecauseItIsStopping() {
	e := newWorkerEnv(s.T())
	w := s.startManual(e)
	ctx := context.Background()
	_, _, err := w.Mutate(ctx, setEnabled(false))
	s.Require().NoError(err)
	s.Require().True(waitReturns(ctx, w, 5*time.Second))

	out, err := e.ctl.Mutate(ctx, setEnabled(true))
	s.Require().NoError(err, "the refusal is not an error for the caller")
	s.False(out.ViaWorker)
	p, err := e.store.Load()
	s.Require().NoError(err)
	s.True(p.Gateway.Enabled, "Start must not be lost to a worker that is leaving")
}

// TestConcurrentStopAndStartNeverLeaveEnabledWithoutAWorker is the overlap
// the serial lifecycle test cannot reach. Whatever order the two calls take,
// the saved policy and the worker must agree once both have returned.
func (s *WorkerSuite) TestConcurrentStopAndStartNeverLeaveEnabledWithoutAWorker() {
	if runtime.GOOS == testOSWindows {
		s.T().Skip("process lifecycle is covered on Unix here")
	}
	s.useTempHome()
	e := newWorkerEnv(s.T())
	s.teardownWorker(e)
	opts := StartOptions{
		Executable: os.Args[0],
		Args:       []string{helperWorkerRunArg},
		Env:        append(os.Environ(), "GATEWAY_HELPER_DIR="+e.store.Dir()),
		Timeout:    20 * time.Second,
	}
	ctx := context.Background()
	_, err := e.ctl.Start(ctx, opts)
	s.Require().NoError(err)

	for round := range 4 {
		var wg sync.WaitGroup
		wg.Go(func() { _ = e.ctl.Stop(ctx, 10*time.Second) })
		wg.Go(func() { _, _ = e.ctl.Start(ctx, opts) })
		wg.Wait()

		s.Eventually(func() bool {
			st, err := e.ctl.Status(ctx)
			if err != nil {
				return false
			}
			if st.Policy.Gateway.Enabled {
				return st.Alive && st.Worker != nil && st.Worker.Status == WorkerListening
			}

			return !st.Alive
		}, 10*time.Second, 50*time.Millisecond, "round %d: policy and worker disagree", round)

		// Back to a running gateway for the next round.
		_, err := e.ctl.Start(ctx, opts)
		s.Require().NoError(err, "round %d", round)
	}
	s.Require().NoError(e.ctl.Stop(ctx, 10*time.Second))
}

func (s *WorkerSuite) teardownWorker(e *workerEnv) {
	s.T().Cleanup(func() {
		_ = e.ctl.terminateOwned()
		if !e.ctl.waitExit(context.Background(), 10*time.Second) {
			s.T().Error("the helper worker did not exit")
		}
	})
}

func (s *WorkerSuite) useTempHome() {
	home, err := os.MkdirTemp("", "gh")
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = os.RemoveAll(home) })
	s.T().Setenv(config.EnvHome, home)
	config.ResetPathManager()
	s.T().Cleanup(config.ResetPathManager)
}

// startManual starts a worker without Run, so a test decides when it waits
// and when it shuts down.
func (s *WorkerSuite) startManual(e *workerEnv) *Worker {
	w, err := NewWorker(WorkerOptions{Store: e.store, Backend: e.fc})
	s.Require().NoError(err)
	ctx, cancel := context.WithCancel(context.Background())
	s.Require().NoError(w.start(ctx))
	s.T().Cleanup(func() {
		cancel()
		w.shutdown(WorkerStopped)
	})

	return w
}
