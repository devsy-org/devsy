//go:build !windows

package engine

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/pkg/pool/audit"
	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

type reviewInventoryWithout struct {
	Store
	id string
}

func (s reviewInventoryWithout) List() ([]session.Session, error) {
	rows, err := s.Store.List()
	return slices.DeleteFunc(rows, func(row session.Session) bool { return row.ID == s.id }), err
}

func (s *EngineSuite) TestReviewListedRetryBeforeCacheOnlyWork() {
	listed := s.sessionIn(session.StateReclaiming)
	absent := s.sessionIn(session.StateBusy)
	s.spawn(listed.ID)
	s.spawn(absent.ID)
	s.Require().NoError(s.eng.reserveExpiry(absent))
	s.eng.trackExpiry(absent, session.EndResult{}, true)
	s.eng.store = reviewInventoryWithout{s.store, absent.ID}
	s.fake.FailNext(providertest.MethodReclaim, errBoom)
	var calls []string
	synctest.Test(s.T(), func(t *testing.T) {
		s.fake.SetHook(func(ctx context.Context, call providertest.Call) {
			if call.Method == providertest.MethodReclaim {
				calls = append(calls, call.Session)
				if call.Session == absent.ID {
					<-ctx.Done()
				}
			}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		err := s.eng.Shutdown(ctx)
		t.Logf("shutdown=%v; listed=%s; cached=%s; calls=%v; listed row=%s; remaining resources=%d",
			err, listed.ID, absent.ID, calls, s.load(listed.ID).State, len(s.fake.Snapshot()))
	})
	s.Equal(session.StateDeleted, s.load(listed.ID).State)
}

func (s *EngineSuite) TestReviewEndAuditFailureDoesNotStarveListedWorkspace() {
	failed := s.sessionIn(session.StateBusy)
	other := s.sessionIn(session.StateBusy)
	s.spawn(failed.ID)
	s.spawn(other.ID)
	s.Require().NoError(s.eng.reserveExpiry(failed))
	s.eng.trackExpiry(failed, session.EndResult{}, true)
	var failedReclaimAudits int
	s.eng.auditor = auditFunc(func(ev audit.Event) error {
		if ev.Session == failed.ID {
			switch ev.Type {
			case envelope.AuditSessionEnd:
				return errBoom
			case eventReclaim:
				failedReclaimAudits++
				time.Sleep(31 * time.Second)
			}
		}
		return s.spy.Write(ev)
	})
	synctest.Test(s.T(), func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		err := s.eng.Shutdown(ctx)
		t.Logf("shutdown=%v; extra reclaim audits=%d; other row=%s; remaining resources=%d",
			err, failedReclaimAudits, s.load(other.ID).State, len(s.fake.Snapshot()))
		s.ErrorIs(err, ErrAuditFailed)
	})
	s.Equal(session.StateDeleted, s.load(other.ID).State)
}
