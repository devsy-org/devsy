//go:build !windows

package docker

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/stretchr/testify/require"
)

const leaseChildStateDir = "DEVSY_TEST_EVENT_LEASE_CHILD_STATE"

func (s *ProviderSuite) TestSharedEventsProbeDoesNotAuthorizeSpawn() {
	_, spec := s.setupEventsHub(), egressTestSpec()
	s.serveUnleasedEvents(&spec)
	l, err := probeLease(filepath.Dir(spec.Egress.EventsSocket))
	s.Require().NoError(err)
	defer l.release()

	second := s.secondEgressProvider()
	err = second.requireEventsLease(scope{pool: spec.Pool, session: spec.Session})
	s.ErrorIs(err, provider.ErrEnforcerUnavailable)
	s.assertSpawnRefusesEventsLease(spec)
}

func (s *ProviderSuite) TestSharedEventsProbeDoesNotAuthorizeStart() {
	hub, spec := s.setupEventsHub(), egressTestSpec()
	ch := s.openEvents(hub, &spec, discardEvents{})
	s.p.waitReady = readyImmediately
	ctx, cancel := context.WithTimeout(s.T().Context(), readyTestLimit)
	defer cancel()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.Require().NoError(ch.Close())
	s.serveUnleasedEvents(&spec)
	l, err := probeLease(filepath.Dir(spec.Egress.EventsSocket))
	s.Require().NoError(err)
	defer l.release()

	err = s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions)
	s.ErrorIs(err, provider.ErrEnforcerUnavailable)
	s.ErrorContains(err, "events channel was not opened with OpenEventsChannel")
}

func (s *ProviderSuite) TestExclusiveEventsOwnerPassesSharedProbe() {
	hub, spec := s.setupEventsHub(), egressTestSpec()
	ch := s.openEvents(hub, &spec, discardEvents{})
	l, err := probeLease(filepath.Dir(ch.Socket()))
	s.ErrorIs(err, errLeaseHeld)
	s.Nil(l)

	ctx, cancel := context.WithTimeout(s.T().Context(), readyTestLimit)
	defer cancel()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.sendReadyLine(ch.Socket(), hubReadyLine)
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions))
}

func (s *ProviderSuite) TestSharedEventsProbeBlocksReclaimAndOpen() {
	hub, spec := s.setupEventsHub(), egressTestSpec()
	path := s.leaveStaleEventSocket(spec)
	dir := filepath.Dir(path)
	l, err := probeLease(dir)
	s.Require().NoError(err)
	s.T().Cleanup(l.release)

	ctx, cancel := context.WithTimeout(s.T().Context(), readyTestLimit)
	defer cancel()
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.FileExists(path)
	s.DirExists(dir)

	s.Require().NoError(os.Remove(path))
	_, err = s.p.OpenEventsChannel(hub, spec.Pool, spec.Session, discardEvents{})
	s.ErrorIs(err, errLeaseHeld)
	_, err = os.Lstat(path)
	s.ErrorIs(err, os.ErrNotExist)

	l.release()
	s.openEvents(hub, &spec, discardEvents{})
}

func TestEventsChannelLeaseChild(t *testing.T) {
	state := os.Getenv(leaseChildStateDir)
	if state == "" {
		t.Skip("only run by the lease crash test")
	}
	p := newLocked(&daemon{}, WithStateDir(state))
	spec := egressTestSpec()
	ch, err := p.OpenEventsChannel(channel.NewHub(nil), spec.Pool, spec.Session, make(eventSink, 1))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, ch.Close()) })
	_, err = os.Stdout.Write([]byte{1})
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, os.Stdin)
	require.NoError(t, err)
}

func (s *ProviderSuite) TestReclaimAfterEventsChannelOwnerIsKilled() {
	hub, spec := s.setupEventsHub(), egressTestSpec()
	ctx, cancel := context.WithTimeout(s.T().Context(), readyTestLimit)
	defer cancel()
	child := startEventsLeaseChild(s.T(), ctx, s.p.stateDir)
	path, err := s.p.EventsSocketPath(spec.Pool, spec.Session)
	s.Require().NoError(err)
	_, err = s.p.OpenEventsChannel(hub, spec.Pool, spec.Session, make(eventSink, 1))
	s.ErrorIs(err, errLeaseHeld)
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.Require().FileExists(path)

	s.Require().NoError(child.Process.Kill())
	s.Require().IsType(&exec.ExitError{}, child.Wait())
	s.Require().FileExists(path)
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.NoDirExists(filepath.Dir(path))
	s.openEvents(hub, &spec, make(eventSink, 1))
}

func startEventsLeaseChild(t *testing.T, ctx context.Context, state string) *exec.Cmd {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	child := &exec.Cmd{
		Path:   executable,
		Args:   []string{executable, "-test.run=^TestEventsChannelLeaseChild$"},
		Env:    append(os.Environ(), leaseChildStateDir+"="+state),
		Stderr: os.Stderr,
	}
	in, err := child.StdinPipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = in.Close() })
	out, err := child.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, child.Start())
	stop := context.AfterFunc(ctx, func() { _ = child.Process.Kill() })
	t.Cleanup(func() {
		stop()
		if child.ProcessState == nil {
			_ = child.Process.Kill()
			_ = child.Wait()
		}
	})
	var ready [1]byte
	_, err = io.ReadFull(out, ready[:])
	require.NoError(t, err)
	require.Equal(t, byte(1), ready[0])
	return child
}

func (s *ProviderSuite) TestReclaimLeavesLeasedEventSocketWithFullBacklog() {
	_, spec := s.setupEventsHub(), egressTestSpec()
	path := s.prepareTestSocketPath(spec)
	l, err := acquireLease(filepath.Dir(path))
	s.Require().NoError(err)
	defer l.release()
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	s.Require().NoError(err)
	defer func() { s.NoError(listener.Close()) }()
	fillTestSocketBacklog(s.T(), listener, path)

	ctx, cancel := context.WithTimeout(s.T().Context(), readyTestLimit)
	defer cancel()
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.FileExists(path)
}

func fillTestSocketBacklog(t *testing.T, listener *net.UnixListener, path string) {
	t.Helper()
	raw, err := listener.SyscallConn()
	require.NoError(t, err)
	var listenErr error
	require.NoError(t, raw.Control(func(fd uintptr) { listenErr = syscall.Listen(int(fd), 1) }))
	if listenErr != nil {
		t.Skipf("cannot shrink the backlog: %v", listenErr)
	}
	for range 8 {
		conn, err := net.DialTimeout("unix", path, 100*time.Millisecond)
		if err != nil {
			require.True(
				t,
				errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EAGAIN) ||
					errors.Is(err, os.ErrDeadlineExceeded),
				"dial with full backlog: %v",
				err,
			)
			return
		}
		t.Cleanup(func() { _ = conn.Close() })
	}
	t.Skip("could not fill the backlog")
}

func TestEventsLeaseRefusesReplacedDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "lease")
	require.NoError(t, os.Mkdir(dir, 0o700))
	l, err := acquireLease(dir)
	require.NoError(t, err)
	defer l.release()
	require.NoError(t, os.Rename(dir, dir+".old"))
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.ErrorContains(t, l.checkPath(dir), "replaced while acquiring lease")
}

func (s *ProviderSuite) TestRemoveEventsDirAfterChannelClose() {
	hub, spec := s.setupEventsHub(), egressTestSpec()
	ch := s.openEvents(hub, &spec, make(eventSink, 1))
	dir := filepath.Dir(ch.Socket())
	s.Require().NoError(s.p.RemoveEventsDir(spec.Pool, spec.Session))
	s.DirExists(dir)
	s.Require().NoError(ch.Close())
	s.Require().NoError(s.p.RemoveEventsDir(spec.Pool, spec.Session))
	s.NoDirExists(dir)
}
