//go:build !windows

package session

import (
	"fmt"
	"time"
)

const pinReason = "reclaim_timeout"

func (s *StoreSuite) TestTransitionCheckOrderPins() {
	sess := s.create()
	_, err := s.store.RecordEnd(sess.ID, testEndReason)
	s.Require().NoError(err)
	cases := []struct {
		name, id string
		from, to State
		want     error
	}{
		{"illegal invalid id", "invalid!", StateQueued, StateBusy, ErrIllegalTransition},
		{"illegal missing id", "p-pool-aaaaaaaaaa", StateQueued, StateBusy, ErrIllegalTransition},
		{"wrong state and end intent", sess.ID, StateReady, StateBusy, ErrStateConflict},
		{"illegal before wrong state", sess.ID, StateReady, StateIdle, ErrIllegalTransition},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			before := s.snapshot()
			got, err := s.store.Transition(tc.id, tc.from, tc.to, "")
			s.Require().ErrorIs(err, tc.want)
			s.Zero(got)
			s.Equal(before, s.snapshot())
		})
	}
}

func (s *StoreSuite) TestTransitionWrongStatePins() {
	sess := s.create()
	before := s.snapshot()
	got, err := s.store.Transition(sess.ID, StateReady, StateBusy, "")
	s.Require().ErrorIs(err, ErrStateConflict)
	s.Zero(got)
	s.Equal(before, s.snapshot())
}

func (s *StoreSuite) TestTransitionEndIntentPins() {
	cases := []struct {
		from, to State
		allowed  bool
	}{
		{StateQueued, StateReclaiming, true},
		{StateSpawning, StateReady, false},
		{StateReady, StateBusy, false},
		{StateIdle, StateBusy, false},
		{StateSpawning, StateFailed, true},
		{StateReady, StateFailed, true},
		{StateBusy, StateFailed, true},
		{StateIdle, StateFailed, true},
		{StateFailed, StateReclaiming, true},
		{StateReclaiming, StateDeleted, true},
		{StateReclaiming, StateOrphaned, true},
		{StateOrphaned, StateReclaiming, true},
		{StateOrphaned, StateDeleted, true},
	}
	for _, tc := range cases {
		s.Run(fmt.Sprintf("%s to %s", tc.from, tc.to), func() {
			s.SetupTest()
			cur := s.endedAtState(tc.from)
			before := s.snapshot()
			next, err := s.store.Transition(cur.ID, tc.from, tc.to, "")
			if !tc.allowed {
				s.Require().ErrorIs(err, ErrStateConflict)
				s.Zero(next)
				s.Equal(before, s.snapshot())
				return
			}
			s.Require().NoError(err)
			s.Equal(cur.EndReason, next.EndReason)
			s.Equal(cur.EndedAt, next.EndedAt)
			s.assertTransitionFields(cur, next, tc.to, "")
		})
	}
}

func (s *StoreSuite) endedAtState(state State) Session {
	sess := s.create()
	if state == StateQueued {
		ended, err := s.store.RecordEnd(sess.ID, testEndReason)
		s.Require().NoError(err)
		return ended
	}
	s.promote()
	paths := map[State][]State{
		StateSpawning: {StateSpawning}, StateReady: {StateSpawning, StateReady},
		StateBusy:       {StateSpawning, StateReady, StateBusy},
		StateIdle:       {StateSpawning, StateReady, StateBusy, StateIdle},
		StateFailed:     {StateSpawning, StateFailed},
		StateReclaiming: {StateSpawning, StateReclaiming},
		StateOrphaned:   {StateSpawning, StateReclaiming, StateOrphaned},
	}
	path := paths[state]
	if state == StateFailed || state == StateReclaiming || state == StateOrphaned {
		ended, err := s.store.RecordEnd(sess.ID, testEndReason)
		s.Require().NoError(err)
		s.move(sess.ID, path...)
		ended, err = s.store.Load(ended.ID)
		s.Require().NoError(err)
		return ended
	}
	s.move(sess.ID, path...)
	ended, err := s.store.RecordEnd(sess.ID, testEndReason)
	s.Require().NoError(err)
	return ended
}

func (s *StoreSuite) TestTransitionStartedAndFieldsPins() {
	states := []State{
		StateQueued,
		StateSpawning,
		StateReady,
		StateBusy,
		StateIdle,
		StateFailed,
		StateReclaiming,
		StateOrphaned,
		StateDeleted,
	}
	for _, from := range states {
		for _, to := range states {
			if !CanTransition(from, to) {
				continue
			}
			s.Run(fmt.Sprintf("%s to %s", from, to), func() {
				s.SetupTest()
				s.assertStartedEdge(from, to)
			})
		}
	}
}

func (s *StoreSuite) assertStartedEdge(from, to State) {
	cur := validSession()
	cur.State = from
	if from == StateReclaiming || from == StateOrphaned {
		cur.Attempts = 2
	}
	s.writeSession(cur)
	s.clock = s.clock.Add(time.Minute).In(time.FixedZone("offset", 3600))
	promoting := from == StateQueued && to == StateSpawning
	reason := pinReason
	var next Session
	if promoting {
		reason = ""
		next = s.promote()
	} else {
		var err error
		next, err = s.store.Transition(cur.ID, from, to, reason)
		s.Require().NoError(err)
	}
	s.Equal(from.requiresStarted() || promoting, next.Started)
	s.assertTransitionFields(cur, next, to, reason)
}

func (s *StoreSuite) assertTransitionFields(cur, next Session, to State, reason string) {
	want := cur
	want.State, want.Reason, want.Updated = to, reason, s.clock.UTC()
	want.Started = next.Started
	s.Equal(want, next)
	s.Same(time.UTC, next.Updated.Location())
	loaded, err := s.store.Load(cur.ID)
	s.Require().NoError(err)
	s.Equal(next, loaded)
}

func (s *StoreSuite) TestTransitionPreservesStartedHistoryPins() {
	for _, started := range []bool{false, true} {
		s.Run(fmt.Sprintf("started %t", started), func() {
			s.SetupTest()
			cur := s.create()
			if started {
				s.promote()
				cur = s.move(cur.ID, StateSpawning, StateReclaiming)
			} else {
				cur = s.move(cur.ID, StateQueued, StateReclaiming)
			}
			s.Equal(started, cur.Started)
			for _, to := range []State{StateOrphaned, StateReclaiming, StateDeleted} {
				next := s.move(cur.ID, cur.State, to)
				s.Equal(started, next.Started)
				s.assertTransitionFields(cur, next, to, "")
				cur = next
			}
		})
	}
}

func (s *StoreSuite) TestTransitionClearsReasonPins() {
	cur := s.create()
	first, err := s.store.Transition(cur.ID, StateQueued, StateReclaiming, pinReason)
	s.Require().NoError(err)
	s.assertTransitionFields(cur, first, StateReclaiming, pinReason)
	next, err := s.store.Transition(cur.ID, StateReclaiming, StateOrphaned, "")
	s.Require().NoError(err)
	s.assertTransitionFields(first, next, StateOrphaned, "")
}
