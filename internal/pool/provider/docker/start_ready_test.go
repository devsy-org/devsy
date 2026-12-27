//go:build !windows

package docker

import (
	"context"
	"io"
	"net"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/provider"
)

const readyTestLimit = 5 * time.Second

func (s *ProviderSuite) TestEnforcedStartRequiresCompatibleHealthyReady() {
	for _, tt := range []struct {
		name, line string
		compatible bool
		mismatch   bool
	}{
		{name: "missing_proto", line: `{"t":"ready"}`, mismatch: true},
		{name: "old_proto", line: `{"t":"ready","proto":1}`, mismatch: true},
		{name: "malformed_ready", line: `{"t":"ready","proto":2,"healthy":true,"extra":1}`},
		{name: "unhealthy", line: `{"t":"ready","proto":2,"healthy":false}`},
		{name: "healthy", line: hubReadyLine, compatible: true},
	} {
		s.Run(tt.name, func() {
			hub, spec := s.setupEventsHub(), egressTestSpec()
			ch := s.openEvents(hub, &spec, discardEvents{})
			err := s.startWhileSendingReady(spec, hub, tt.line)
			if tt.compatible {
				s.Require().NoError(err)
				s.True(s.d.workspaceState(spec.Pool, spec.Session).Running)
			} else {
				s.ErrorIs(err, provider.ErrEnforcerUnavailable)
				if tt.mismatch {
					s.ErrorIs(err, channel.ErrProtocolMismatch)
					s.NotErrorIs(
						err,
						context.DeadlineExceeded,
						"a mismatch must not wait out the bound",
					)
					s.ErrorContains(err, "sidecar and pool protocol versions differ")
				} else {
					s.ErrorIs(err, context.DeadlineExceeded)
					s.ErrorContains(err, "sidecar did not become ready")
				}
				s.assertNoWorkspaceCreate(spec.Session)
				s.assertNetworksAndConfigRemain(spec)
				s.Eventually(func() bool { return ch.Stats().Invalid == 1 },
					readyTestLimit, 5*time.Millisecond)
			}
			s.Require().NoError(s.p.Reclaim(s.T().Context(), spec.Pool, spec.Session))
			s.Zero(s.d.count())
		})
	}
}

func (s *ProviderSuite) startWhileSendingReady(
	spec provider.Spec, hub *channel.Hub, line string,
) error {
	s.T().Helper()
	ctx, cancel := context.WithTimeout(s.T().Context(), readyTestLimit)
	defer cancel()
	s.p.readyBound = 500 * time.Millisecond
	waiting := make(chan time.Time, 1)
	s.p.waitReady = func(ctx context.Context, id string) error {
		deadline, _ := ctx.Deadline()
		waiting <- deadline
		return hub.Wait(ctx, id)
	}
	s.Require().NoError(s.p.Spawn(ctx, spec))
	result := make(chan error, 1)
	go func() { result <- s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions) }()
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
