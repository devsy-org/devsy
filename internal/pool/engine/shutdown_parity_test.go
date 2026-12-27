//go:build !windows

package engine

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/internal/pool/audit"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
)

func (s *EngineSuite) TestShutdownMatchesMainRemovalCounts() {
	for _, tc := range []struct {
		name    string
		seconds []int
		main    shutdownParityResult
	}{
		{"busy and queued", []int{16, 0}, shutdownParityResult{deleted: 2, removed: 1}},
		{"two slow", []int{16, 16}, shutdownParityResult{deleted: 1, removed: 1}},
		{"three fit", []int{4, 10, 12}, shutdownParityResult{deleted: 3, removed: 3}},
		{"lone", []int{12}, shutdownParityResult{deleted: 1, removed: 1}},
		{"hung first", []int{-1, 5}, shutdownParityResult{}},
	} {
		s.Run(tc.name, func() {
			ids := s.shutdownParityRows(tc.seconds)
			var calls []string
			observe := func(id string) { calls = append(calls, id) }
			result := s.runTimedShutdown(ids, tc.seconds, observe)
			s.T().Logf("deleted rows=%d, removed workspaces=%d", result.deleted, result.removed)
			s.Equal(tc.main, result)
			if tc.seconds[0] < 0 {
				s.Equal(ids[:1], calls, "main's first call consumes all grace")
			}
		})
	}
}

func (s *EngineSuite) TestShutdownReclaimsLaterQueuedRowAfterLiveWorkspace() {
	seconds := []int{16, 0}
	ids := s.shutdownParityRows(seconds)
	s.eng.auditor = auditFunc(func(ev audit.Event) error {
		if ev.Session == ids[1] && ev.Type == eventReclaim {
			time.Sleep(31 * time.Second)
		}
		return s.spy.Write(ev)
	})
	var calls []string
	result := s.runTimedShutdown(ids, seconds, func(id string) {
		calls = append(calls, id)
		row, err := s.store.Load(ids[1])
		s.Require().NoError(err)
		s.Equal(session.StateReclaiming, row.State)
	})
	s.Equal(ids, calls)
	s.Equal(shutdownParityResult{deleted: 2, removed: 1}, result)
}

func (s *EngineSuite) shutdownParityRows(seconds []int) []string {
	s.T().Helper()
	for range 32 {
		s.setupWithLimits(session.Limits{MaxConcurrent: 3, MaxQueued: 3})
		var ids []string
		for _, duration := range seconds {
			if duration == 0 {
				ids = append(ids, s.sessionIn(session.StateQueued).ID)
			} else {
				id := s.sessionIn(session.StateBusy).ID
				s.spawn(id)
				ids = append(ids, id)
			}
		}
		if !slices.Contains(seconds, 0) || slices.IsSorted(ids) {
			slices.Sort(ids)
			return ids
		}
	}
	s.T().Fatal("could not generate a busy ID that sorts before the queued ID")
	return nil
}

type shutdownParityResult struct{ deleted, removed int }

func (s *EngineSuite) runTimedShutdown(
	ids []string,
	seconds []int,
	onReclaim func(string),
) shutdownParityResult {
	s.T().Helper()
	synctest.Test(s.T(), func(t *testing.T) {
		s.fake.SetHook(timedReclaim(ids, seconds, onReclaim))
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		err := s.eng.Shutdown(ctx)
		if err != nil {
			t.Log(err)
		}
	})
	var result shutdownParityResult
	for _, id := range ids {
		if s.load(id).State == session.StateDeleted {
			result.deleted++
		}
	}
	left := map[string]bool{}
	for _, r := range s.fake.Snapshot() {
		left[r.Labels[provider.LabelSession]] = true
	}
	for i, id := range ids {
		if seconds[i] != 0 && !left[id] {
			result.removed++
		}
	}
	return result
}

func timedReclaim(
	ids []string,
	seconds []int,
	observe func(string),
) func(context.Context, providertest.Call) {
	return func(ctx context.Context, call providertest.Call) {
		if call.Method != providertest.MethodReclaim {
			return
		}
		if observe != nil {
			observe(call.Session)
		}
		seconds := seconds[slices.Index(ids, call.Session)]
		switch {
		case seconds < 0:
			<-ctx.Done()
		case seconds > 0:
			waitForParityDelay(ctx, time.Duration(seconds)*time.Second)
		}
	}
}

func waitForParityDelay(ctx context.Context, delay time.Duration) {
	select {
	case <-time.After(delay):
	case <-ctx.Done():
	}
}
