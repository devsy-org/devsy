package workspacelogs

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLatestHookFailuresReportsTheNewestRunOnly(t *testing.T) {
	s, clock := newTestStore(t)

	old := newRun(t, s, "uid-fixed")
	oldProducer := newProducer(t, s, old)
	seq := newSeq(old, oldProducer)
	mustAppend(t, s, seq.invocation(NewID(), "onCreateCommand", InvocationFailed))

	broken := newRun(t, s, "uid-broken")
	brokenProducer := newProducer(t, s, broken)
	brokenSeq := newSeq(broken, brokenProducer)
	invocation := NewID()
	mustAppend(t, s,
		brokenSeq.invocation(invocation, "postCreateCommand", InvocationRunning),
		brokenSeq.output(invocation, StreamStdout, `"kind":"invocation"`),
		brokenSeq.invocation(invocation, "postCreateCommand", InvocationFailed),
	)

	clock.Advance(time.Minute)
	fixed := newRun(t, s, "uid-fixed")
	fixedProducer := newProducer(t, s, fixed)
	fixedSeq := newSeq(fixed, fixedProducer)
	mustAppend(t, s, fixedSeq.invocation(NewID(), "onCreateCommand", InvocationSucceeded))

	failures := s.LatestHookFailures("default", []string{"uid-fixed", "uid-broken", ""})

	require.Len(t, failures, 1)
	assert.Equal(t, broken, failures["uid-broken"].RunID)
	assert.Equal(t, invocation, failures["uid-broken"].InvocationID)
	assert.Equal(t, "postCreateCommand", failures["uid-broken"].Hook)
	assert.Empty(t, s.LatestHookFailures("other", []string{"uid-broken"}))
}
