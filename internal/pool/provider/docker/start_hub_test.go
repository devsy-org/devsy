//go:build !windows

package docker

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/stretchr/testify/require"
)

const hubReadyLine = `{"t":"ready","proto":2,"healthy":true}`

type eventSink chan egress.Denial

func (s eventSink) Denied(d egress.Denial) { s <- d }

func (eventSink) Allowed(egress.Allow) bool { return true }

func (s *ProviderSuite) TestEnforcedStartWithEventsHub() {
	root := shortEgressDir(s.T())
	state := filepath.Join(root, strings.Repeat("s", 60-len(root)-1))
	hub := s.setupEventsHubAt(root, state)
	spec := egressTestSpec()
	spec.Pool = strings.Repeat("p", 32)
	spec.Session = "p-" + spec.Pool + "-abcdefghij"
	ch := s.openEvents(hub, &spec, make(eventSink, 1))
	s.assertCompactEventsPath(ch.Socket(), spec)
	ctx, cancel := context.WithTimeout(s.T().Context(), readyTestLimit)
	defer cancel()
	s.Require().NoError(s.p.Spawn(ctx, spec))

	done := make(chan error, 1)
	go func() { done <- s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions) }()
	s.Require().Eventually(func() bool {
		sidecar, ok := s.d.named(kindSidecar, resourcePrefix+spec.Session+"-sidecar")
		return ok && sidecar.began != 0
	}, readyTestLimit, 5*time.Millisecond)
	s.False(s.workspaceExists(spec.Session))
	s.sendReadyLine(ch.Socket(), hubReadyLine)
	select {
	case err := <-done:
		s.Require().NoError(err)
	case <-ctx.Done():
		s.Require().FailNow("Start did not finish")
	}
	s.True(s.d.workspaceState(spec.Pool, spec.Session).Running)
	s.assertEventsMounts(spec)
	s.Require().NoError(ch.Close())
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.NoDirExists(filepath.Dir(ch.Socket()))
}

func (s *ProviderSuite) assertCompactEventsPath(path string, spec provider.Spec) {
	s.T().Helper()
	s.Equal(filepath.Join(s.p.stateDir, "ev", "011bf3ed603229b8", socketName), path)
	s.LessOrEqual(len(path), 100)
	s.NotContains(path, spec.Pool)
	s.NotContains(path, spec.Session)
	again, err := s.p.EventsSocketPath(spec.Pool, spec.Session)
	s.Require().NoError(err)
	s.Equal(path, again)
}

func (s *ProviderSuite) TestOpenEventsChannelRejectsOverlongStatePathWithoutCreatingDirs() {
	root := shortEgressDir(s.T())
	state := filepath.Join(root, strings.Repeat("s", 80-len(root)-1))
	hub := s.setupEventsHubAt(root, state)
	spec := egressTestSpec()
	_, err := s.p.OpenEventsChannel(hub, spec.Pool, spec.Session, make(eventSink, 1))
	s.ErrorContains(err, "egress socket path is longer than 100 bytes")
	entries, err := os.ReadDir(root)
	s.Require().NoError(err)
	s.Empty(entries)
}

func (s *ProviderSuite) TestEnforcedStartFailsWithoutHubReadiness() {
	for _, registered := range []bool{false, true} {
		name := "unknown"
		if registered {
			name = "silent"
		}
		s.Run(name, func() {
			hub, spec := s.setupEventsHub(), egressTestSpec()
			if registered {
				s.openEvents(hub, &spec, make(eventSink, 1))
				s.p.readyBound = 30 * time.Millisecond
			} else {
				s.openEvents(channel.NewHub(nil), &spec, make(eventSink, 1))
			}
			ctx, cancel := context.WithTimeout(s.T().Context(), readyTestLimit)
			defer cancel()
			s.Require().NoError(s.p.Spawn(ctx, spec))
			err := s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions)
			s.ErrorIs(err, provider.ErrEnforcerUnavailable)
			if registered {
				s.ErrorIs(err, context.DeadlineExceeded)
			} else {
				s.ErrorContains(err, "egress session channel is not open")
				s.NotErrorIs(err, context.DeadlineExceeded)
			}
			s.assertNoWorkspaceCreate(spec.Session)
			s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
		})
	}
}

func (s *ProviderSuite) TestEventsHubSeparatesSessionSinks() {
	hub := s.setupEventsHub()
	a, b := egressTestSpec(), egressTestSpec()
	b.Session = s.sessionID(b.Pool)
	sinkA, sinkB := make(eventSink, 2), make(eventSink, 2)
	aChannel := s.openEvents(hub, &a, sinkA)
	bChannel := s.openEvents(hub, &b, sinkB)
	s.NotEqual(filepath.Dir(aChannel.Socket()), filepath.Dir(bChannel.Socket()))
	s.sendDenial(aChannel.Socket(), "a.example.com")
	s.sendDenial(bChannel.Socket(), "b.example.com")
	ctx, cancel := context.WithTimeout(s.T().Context(), readyTestLimit)
	defer cancel()
	s.Require().NoError(hub.Wait(ctx, a.Session))
	s.Require().NoError(hub.Wait(ctx, b.Session))
	s.Require().NoError(aChannel.Close())
	s.Require().NoError(bChannel.Close())
	s.assertSingleDenial(sinkA, "a.example.com")
	s.assertSingleDenial(sinkB, "b.example.com")
}

func (s *ProviderSuite) TestOpenEventsChannelRefusesUnsafeDirectories() {
	for _, name := range []string{"session symlink", "events symlink", "session mode"} {
		s.Run(name, func() {
			hub, spec := s.setupEventsHub(), egressTestSpec()
			path, err := s.p.EventsSocketPath(spec.Pool, spec.Session)
			s.Require().NoError(err)
			dir := filepath.Dir(path)
			switch name {
			case "events symlink":
				s.makeUnsafeConfigDir("symlink", filepath.Dir(dir))
				s.Require().NoError(os.Mkdir(dir, 0o700))
			case "session symlink":
				s.makeUnsafeConfigDir("symlink", dir)
			default:
				s.Require().NoError(os.MkdirAll(dir, 0o700))
				s.chmodTestDir(dir, 0o755)
			}
			_, err = s.p.OpenEventsChannel(hub, spec.Pool, spec.Session, make(eventSink, 1))
			s.ErrorContains(err, "private directory with mode 0700")
			_, err = os.Lstat(path)
			s.ErrorIs(err, os.ErrNotExist)
		})
	}
}

func (s *ProviderSuite) TestOpenEventsChannelRefusesForeignSession() {
	hub, spec := s.setupEventsHub(), egressTestSpec()
	_, err := s.p.OpenEventsChannel(hub, "other", spec.Session, make(eventSink, 1))
	s.ErrorIs(err, provider.ErrInvalidSession)
	s.NoDirExists(s.p.stateDir)
}

func (s *ProviderSuite) TestOpenEventsChannelRejectsDuplicatesAndCloseKeepsDirectory() {
	hub, spec := s.setupEventsHub(), egressTestSpec()
	sink := make(eventSink, 1)
	ch := s.openEvents(hub, &spec, sink)
	_, err := s.p.OpenEventsChannel(hub, spec.Pool, spec.Session, sink)
	s.ErrorIs(err, errLeaseHeld)
	second := s.secondEgressProvider()
	_, err = second.OpenEventsChannel(channel.NewHub(nil), spec.Pool, spec.Session, sink)
	s.ErrorIs(err, errLeaseHeld)
	path := ch.Socket()
	s.checkConfigPermissions(path, s.p.stateDir)
	s.Require().NoError(ch.Close())
	_, err = os.Lstat(path)
	s.ErrorIs(err, os.ErrNotExist)
	s.DirExists(filepath.Dir(path))
	reopened, err := second.OpenEventsChannel(channel.NewHub(nil), spec.Pool, spec.Session, sink)
	s.Require().NoError(err)
	s.Require().NoError(reopened.Close())
}

func (s *ProviderSuite) TestOpenEventsChannelReleasesLeaseOnFailure() {
	hub, spec := s.setupEventsHub(), egressTestSpec()
	_, err := s.p.OpenEventsChannel(hub, spec.Pool, spec.Session, nil)
	s.Require().ErrorContains(err, "needs a sink")
	path, err := s.p.EventsSocketPath(spec.Pool, spec.Session)
	s.Require().NoError(err)
	l, err := acquireLease(filepath.Dir(path))
	s.Require().NoError(err)
	l.release()
	s.NoFileExists(path)
}

func (s *ProviderSuite) TestReclaimRemovesStaleEventSocketAndAllowsOpen() {
	hub, spec := s.setupEventsHub(), egressTestSpec()
	path := s.leaveStaleEventSocket(spec)
	dir := filepath.Dir(path)
	_, err := s.p.OpenEventsChannel(hub, spec.Pool, spec.Session, make(eventSink, 1))
	s.Require().ErrorContains(err, "Reclaim removes stale sockets")
	s.Require().ErrorContains(err, "path already exists")
	s.Require().NoError(s.p.Reclaim(s.T().Context(), spec.Pool, spec.Session))
	_, err = os.Lstat(path)
	s.ErrorIs(err, os.ErrNotExist)
	s.NoDirExists(dir)
	s.Require().NoError(s.p.Reclaim(s.T().Context(), spec.Pool, spec.Session))
	s.openEvents(hub, &spec, make(eventSink, 1))
}

func (s *ProviderSuite) TestSpawnRefusesUnleasedEventsSocketAndReclaimRemovesIt() {
	_, spec := s.setupEventsHub(), egressTestSpec()
	s.serveUnleasedEvents(&spec)
	s.assertSpawnRefusesEventsLease(spec)
	s.Zero(s.d.count())
	s.Require().FileExists(spec.Egress.EventsSocket)
	s.Require().NoError(s.p.Reclaim(s.T().Context(), spec.Pool, spec.Session))
	s.NoFileExists(spec.Egress.EventsSocket)
	s.NoDirExists(filepath.Dir(spec.Egress.EventsSocket))
}

func (s *ProviderSuite) TestSpawnRefusesMissingEventsLeaseDirectory() {
	_, spec := s.setupEventsHub(), egressTestSpec()
	path, err := s.p.EventsSocketPath(spec.Pool, spec.Session)
	s.Require().NoError(err)
	spec.Egress.EventsSocket = path
	s.useEgressIdentity(1234, 5678)
	s.NoDirExists(filepath.Dir(path))
	s.assertSpawnRefusesEventsLease(spec)
}

func (s *ProviderSuite) TestStartRefusesUnleasedEventsSocket() {
	hub, spec := s.setupEventsHub(), egressTestSpec()
	ch := s.openEvents(hub, &spec, discardEvents{})
	s.p.waitReady = readyImmediately
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.Require().NoError(ch.Close())
	s.serveUnleasedEvents(&spec)

	path := s.p.configPath(scope{pool: spec.Pool, session: spec.Session})
	config, err := os.Stat(path)
	s.Require().NoError(err)
	commands, inventory := len(s.d.commands()), s.d.inventory()
	err = s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions)
	s.ErrorIs(err, provider.ErrEnforcerUnavailable)
	s.ErrorContains(err, "events channel was not opened with OpenEventsChannel")
	s.Equal(inventory, s.d.inventory())
	for _, args := range s.d.commands()[commands:] {
		s.Contains([]string{nounContainer, kindNetwork}, args[0])
		s.Contains([]string{"ls", verbInspect}, args[1])
	}
	after, err := os.Stat(path)
	s.Require().NoError(err)
	s.True(os.SameFile(config, after))
	s.Equal(config.ModTime(), after.ModTime())
}

func (s *ProviderSuite) assertSpawnRefusesEventsLease(spec provider.Spec) {
	s.T().Helper()
	before := len(s.d.commands())
	err := s.p.Spawn(s.T().Context(), spec)
	s.ErrorIs(err, provider.ErrEnforcerUnavailable)
	s.ErrorContains(err, "events channel was not opened with OpenEventsChannel")
	s.Len(s.d.commands(), before)
	s.NoFileExists(s.p.configPath(scope{pool: spec.Pool, session: spec.Session}))
}

func (s *ProviderSuite) serveUnleasedEvents(spec *provider.Spec) {
	s.T().Helper()
	path := s.prepareTestSocketPath(*spec)
	ln, err := channel.Listen(path)
	s.Require().NoError(err)
	t := s.T()
	t.Cleanup(func() { closeTestSocket(t, ln) })
	spec.Egress.EventsSocket = path
	s.setSocketIdentity(path)
	events := newRealEventServer(t)
	events.serve(t, ln)
	s.sendReadyLine(path, hubReadyLine)
	ctx, cancel := context.WithTimeout(t.Context(), readyTestLimit)
	defer cancel()
	s.Require().NoError(events.waitReady(ctx, spec.Session))
}

func (s *ProviderSuite) TestReclaimLeavesLiveEventsChannelForClose() {
	hub, spec := s.setupEventsHub(), egressTestSpec()
	ch := s.openEvents(hub, &spec, make(eventSink, 1))
	ctx, cancel := context.WithTimeout(s.T().Context(), readyTestLimit)
	defer cancel()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.Zero(s.d.count())
	s.NoFileExists(s.p.configPath(scope{pool: spec.Pool, session: spec.Session}))
	s.Require().FileExists(ch.Socket())

	s.sendReadyLine(ch.Socket(), hubReadyLine)
	s.Require().NoError(hub.Wait(ctx, spec.Session))
	s.Require().NoError(ch.Close())
	s.Equal(channel.ServerStats{}, ch.Stats())
	s.NoFileExists(ch.Socket())
	s.DirExists(filepath.Dir(ch.Socket()))
	s.assertSpawnRefusesEventsLease(spec)
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.NoDirExists(filepath.Dir(ch.Socket()))
}

func (s *ProviderSuite) TestReclaimRemovesStaleModeZeroEventSocket() {
	_, spec := s.setupEventsHub(), egressTestSpec()
	path := s.prepareTestSocketPath(spec)
	l, err := acquireLease(filepath.Dir(path))
	s.Require().NoError(err)
	s.T().Cleanup(l.release)
	s.leaveStaleEventSocket(spec)
	s.Require().NoError(os.Chmod(path, 0))
	l.release()
	ctx, cancel := context.WithTimeout(s.T().Context(), readyTestLimit)
	defer cancel()
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.NoFileExists(path)
	s.NoDirExists(filepath.Dir(path))
}

func (s *ProviderSuite) TestReclaimRefusesUnexpectedFileInSocketDir() {
	_, spec := s.setupEventsHub(), egressTestSpec()
	socket := s.leaveStaleEventSocket(spec)
	dir := filepath.Dir(socket)
	extra := filepath.Join(dir, "keep")
	s.Require().NoError(os.WriteFile(extra, []byte("keep"), 0o600))
	s.ErrorContains(s.p.Reclaim(s.T().Context(), spec.Pool, spec.Session),
		"unexpected file in egress socket directory")
	s.DirExists(dir)
	s.FileExists(extra)
	s.FileExists(socket)
}

func (s *ProviderSuite) TestReclaimRefusesNonSocketAtEventsPath() {
	_, spec := s.setupEventsHub(), egressTestSpec()
	path, err := s.p.EventsSocketPath(spec.Pool, spec.Session)
	s.Require().NoError(err)
	s.Require().NoError(os.MkdirAll(filepath.Dir(path), 0o700))
	s.Require().NoError(os.WriteFile(path, []byte("keep"), 0o600))
	s.ErrorContains(s.p.Reclaim(s.T().Context(), spec.Pool, spec.Session), "not a Unix socket")
	s.FileExists(path)
}

func (s *ProviderSuite) TestReclaimRefusesSymlinkAtEventsPath() {
	_, spec := s.setupEventsHub(), egressTestSpec()
	link := s.leaveStaleEventSocket(spec)
	target := filepath.Join(shortEgressDir(s.T()), "target.sock")
	s.Require().NoError(os.Rename(link, target))
	s.Require().NoError(os.Symlink(target, link))
	s.ErrorContains(s.p.Reclaim(s.T().Context(), spec.Pool, spec.Session), "not a Unix socket")
	dest, err := os.Readlink(link)
	s.Require().NoError(err)
	s.Equal(target, dest)
	info, err := os.Lstat(target)
	s.Require().NoError(err)
	s.Equal(os.ModeSocket, info.Mode().Type())
}

func (s *ProviderSuite) TestReclaimRefusesDirectoryAtEventsPath() {
	_, spec := s.setupEventsHub(), egressTestSpec()
	path, err := s.p.EventsSocketPath(spec.Pool, spec.Session)
	s.Require().NoError(err)
	s.Require().NoError(os.MkdirAll(path, 0o700))
	keep := filepath.Join(path, "keep")
	s.Require().NoError(os.WriteFile(keep, nil, 0o600))
	s.ErrorContains(s.p.Reclaim(s.T().Context(), spec.Pool, spec.Session), "not a Unix socket")
	s.DirExists(path)
	s.FileExists(keep)
}

func (s *ProviderSuite) setupEventsHub() *channel.Hub {
	s.T().Helper()
	root := shortEgressDir(s.T())
	return s.setupEventsHubAt(root, filepath.Join(root, "s"))
}

func (s *ProviderSuite) setupEventsHubAt(root, state string) *channel.Hub {
	hub := channel.NewHub(nil)
	s.p = newLocked(s.d, WithStateDir(state),
		WithLockDir(filepath.Join(root, "l")), WithEgressReadiness(hub.Wait))
	s.p.settle = time.Millisecond
	return hub
}

func (s *ProviderSuite) openEvents(
	hub *channel.Hub, spec *provider.Spec, sink channel.Sink,
) *channel.Channel {
	s.T().Helper()
	ch, err := s.p.OpenEventsChannel(hub, spec.Pool, spec.Session, sink)
	s.Require().NoError(err)
	t := s.T()
	t.Cleanup(func() { require.NoError(t, ch.Close()) })
	path, err := s.p.EventsSocketPath(spec.Pool, spec.Session)
	s.Require().NoError(err)
	s.Equal(path, ch.Socket())
	spec.Egress.EventsSocket = path
	s.setSocketIdentity(path)
	return ch
}

func (s *ProviderSuite) assertEventsMounts(spec provider.Spec) {
	s.T().Helper()
	var sidecar, workspace []string
	for _, args := range s.d.commands() {
		if args[0] != nounContainer || args[1] != verbCreate {
			continue
		}
		if slices.Contains(args, sidecarRoleLabel) {
			sidecar = args
		} else {
			workspace = args
		}
	}
	s.Require().NotEmpty(sidecar)
	s.Require().NotEmpty(workspace)
	s.Contains(sidecar, bindMount(spec.Egress.EventsSocket, socketTarget))
	s.NotContains(strings.Join(workspace, " "), s.p.stateDir)
}

func (s *ProviderSuite) sendDenial(socket, host string) {
	s.T().Helper()
	line := `{"t":"deny","host":"` + host + `","port":443,"reason":"not_allowed"}`
	s.sendReadyLine(socket, hubReadyLine+"\n"+line)
}

func (s *ProviderSuite) assertSingleDenial(sink eventSink, host string) {
	s.T().Helper()
	s.Require().Len(sink, 1)
	s.Equal(host, (<-sink).Host)
}

func (s *ProviderSuite) leaveStaleEventSocket(spec provider.Spec) string {
	s.T().Helper()
	path := s.prepareTestSocketPath(spec)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	s.Require().NoError(err)
	listener.SetUnlinkOnClose(false)
	s.Require().NoError(listener.Close())
	return path
}

func (s *ProviderSuite) prepareTestSocketPath(spec provider.Spec) string {
	s.T().Helper()
	path, err := s.p.EventsSocketPath(spec.Pool, spec.Session)
	s.Require().NoError(err)
	s.Require().NoError(os.MkdirAll(filepath.Dir(path), 0o700))
	return path
}
