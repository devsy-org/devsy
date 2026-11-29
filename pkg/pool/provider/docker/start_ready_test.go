//go:build !windows

package docker

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/provider"
)

const readyTestLimit = 5 * time.Second

func (s *ProviderSuite) TestEnforcedStartRequiresCompatibleReadyLine() {
	for _, tt := range []struct {
		name, line string
		compatible bool
	}{
		{name: "missing_proto", line: `{"t":"ready"}`},
		{name: "wrong_proto", line: `{"t":"ready","proto":2}`},
		{name: "current_proto", line: `{"t":"ready","proto":1}`, compatible: true},
	} {
		s.Run(tt.name, func() {
			spec, events := s.listenForStartReady()
			err := s.startWhileSendingReady(spec, events, tt.line)
			if tt.compatible {
				s.Require().NoError(err)
				s.True(s.d.workspaceState(spec.Pool, spec.Session).Running)
			} else {
				s.ErrorIs(err, provider.ErrEnforcerUnavailable)
				s.ErrorIs(err, context.DeadlineExceeded)
				s.assertNoWorkspaceCreate(spec.Session)
				s.assertNetworksAndConfigRemain(spec)
				s.Eventually(func() bool { return events.server.Stats().Invalid == 1 },
					readyTestLimit, 5*time.Millisecond)
			}
			s.Require().NoError(s.p.Reclaim(s.T().Context(), spec.Pool, spec.Session))
			s.Zero(s.d.count())
		})
	}
}

func (s *ProviderSuite) listenForStartReady() (provider.Spec, *realEvents) {
	s.T().Helper()
	spec := egressTestSpec()
	s.p.stateDir = filepath.Join(shortEgressDir(s.T()), "s")
	socket, err := s.p.EventsSocketPath(spec.Pool, spec.Session)
	s.Require().NoError(err)
	spec.Egress.EventsSocket = socket
	ln := realEgressSocket(s.T(), spec)
	uid := os.Geteuid()
	if uid == 0 {
		uid = 1234
		s.Require().NoError(os.Chown(socket, uid, -1))
	}
	s.useEgressIdentity(uid, 5678)
	events := newRealEventServer(s.T())
	events.serve(s.T(), ln)
	return spec, events
}

func (s *ProviderSuite) startWhileSendingReady(
	spec provider.Spec, events *realEvents, line string,
) error {
	s.T().Helper()
	ctx, cancel := context.WithTimeout(s.T().Context(), readyTestLimit)
	defer cancel()
	s.p.readyBound = 500 * time.Millisecond
	waiting := make(chan time.Time, 1)
	s.p.waitReady = func(ctx context.Context, id string) error {
		deadline, _ := ctx.Deadline()
		waiting <- deadline
		return events.waitReady(ctx, id)
	}
	s.Require().NoError(s.p.Spawn(ctx, spec))
	result := make(chan error, 1)
	go func() { result <- s.p.Start(ctx, spec.Pool, spec.Session) }()
	select {
	case deadline := <-waiting:
		s.Require().False(deadline.IsZero())
		s.LessOrEqual(time.Until(deadline), s.p.readyBound)
	case err := <-result:
		s.Require().FailNow("Start returned before waiting for ready", "%v", err)
	case <-ctx.Done():
		s.Require().FailNow("Start did not wait for ready")
	}
	enforcer, ok := s.d.named(kindSidecar, resourcePrefix+spec.Session+"-sidecar")
	s.Require().True(ok)
	s.NotZero(enforcer.began)
	s.False(s.workspaceExists(spec.Session))
	s.sendReadyLine(spec.Egress.EventsSocket, line)
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		s.Require().FailNow("Start exceeded its readiness bound")
		return ctx.Err()
	}
}

func (s *ProviderSuite) sendReadyLine(socket, line string) {
	s.T().Helper()
	conn, err := net.DialTimeout("unix", socket, readyTestLimit)
	s.Require().NoError(err)
	defer func() { _ = conn.Close() }()
	s.Require().NoError(conn.SetWriteDeadline(time.Now().Add(readyTestLimit)))
	_, err = io.WriteString(conn, line+"\n")
	s.Require().NoError(err)
}
