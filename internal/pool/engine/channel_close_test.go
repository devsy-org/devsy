//go:build !windows

package engine

import (
	"context"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy-signals/attrkey"
	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/session"
)

type closeTestChannels struct {
	*channel.Hub
	path     string
	sink     *closeTestSink
	released int
}

func (c *closeTestChannels) Open(s session.Session) (SessionChannel, error) {
	return c.Hub.Open(s.ID, c.path, c.sink, channel.WithOnClosed(func() { c.released++ }))
}

type closeTestSink struct {
	calls int
	fail  func() error
}

func (*closeTestSink) Denied(egress.Denial)      {}
func (*closeTestSink) Allowed(egress.Allow) bool { return true }

func (s *closeTestSink) Close() error {
	s.calls++
	if s.calls == 1 {
		return s.fail()
	}
	return nil
}

func (s *EngineSuite) TestRunFinishesWhenRealChannelCloseFails() {
	for _, tc := range []struct {
		name string
		fail func() error
		want error
	}{
		{name: "error", fail: func() error { return errBoom }, want: errBoom},
		{name: "panic", fail: func() error { panic(runPanicCanary) }, want: ErrRunPanic},
	} {
		s.Run(tc.name, func() {
			s.setupWithLimits(session.Limits{MaxConcurrent: 1})
			s.checkRealChannelClose(tc.fail, tc.want)
		})
	}
}

func (s *EngineSuite) checkRealChannelClose(fail func() error, want error) {
	s.T().Helper()
	f := s.setupRun()
	ch := s.realCloseTestChannels(func() error {
		s.Empty(f.provider.Snapshot(), "provider reclaim must precede channel close")
		return fail()
	})
	f.eng.channels = ch
	f.provider.wait = func(context.Context, string) error { return nil }
	ctx := s.T().Context()
	adm, err := f.eng.RunWithResult(ctx, runKey, completedRunJob)
	s.Require().ErrorIs(err, want)
	s.NotContains(err.Error(), runPanicCanary)
	s.Require().NotErrorIs(err, ErrReclaimIncomplete)
	s.Empty(f.eng.openChannels)
	s.NoFileExists(ch.path)
	s.Equal(1, ch.released)

	s.now = Due(adm.Session)
	_, err = f.eng.Sweep(ctx)
	s.Require().NoError(err)
	id := adm.Session.ID
	s.Equal(session.StateDeleted, s.load(id).State)
	s.Equal(1, ch.sink.calls)
	s.checkCompletedReplay(f, id)
	s.checkSingleFailedCloseAudit(id)
	_, err = s.store.Admit("released-capacity")
	s.Require().NoError(err)
}

func (s *EngineSuite) realCloseTestChannels(fail func() error) *closeTestChannels {
	s.T().Helper()
	dir, err := os.MkdirTemp("/tmp", "pool-close-")
	s.Require().NoError(err)
	s.T().Cleanup(func() { s.NoError(os.RemoveAll(dir)) })
	ch := &closeTestChannels{
		Hub: channel.NewHub(nil), path: filepath.Join(dir, "events.sock"),
		sink: &closeTestSink{fail: fail},
	}
	s.T().Cleanup(func() { s.NoError(ch.Close()) })
	return ch
}

func (s *EngineSuite) checkSingleFailedCloseAudit(id string) {
	s.T().Helper()
	var results []any
	for _, ev := range s.events() {
		if ev.Session == id && ev.Type == eventReclaim {
			results = append(results, ev.Data[attrkey.ReclaimResult])
		}
	}
	s.Equal([]any{resultFailed}, results)
}
