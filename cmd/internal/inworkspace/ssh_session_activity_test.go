package inworkspace

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionActivityIsHeldOnlyWhileAClientIsAttached(t *testing.T) {
	started, stopped := 0, 0
	lost := make(chan error, 2)
	activity := &sessionActivity{
		enabled: true,
		start: func(ctx context.Context, _ time.Duration) (context.Context, func(), error) {
			started++
			workCtx, cancel := context.WithCancel(ctx)
			return workCtx, func() { stopped++; cancel() }, nil
		},
		lost: func(err error) { lost <- err },
	}

	require.NoError(t, activity.follow(t.Context(), 0))
	require.NoError(t, activity.follow(t.Context(), time.Second))
	assert.Equal(t, []int{1, 0}, []int{started, stopped})

	require.NoError(t, activity.follow(t.Context(), sessionActivityLinger+time.Second))
	require.NoError(t, activity.follow(t.Context(), time.Hour))
	assert.Equal(t, []int{1, 1}, []int{started, stopped})

	require.NoError(t, activity.follow(t.Context(), 0))
	activity.close()
	require.NoError(t, activity.follow(t.Context(), 0))
	assert.Equal(t, []int{2, 2}, []int{started, stopped})
	assert.Empty(t, lost)
}

type recordedWaits []time.Duration

func (r *recordedWaits) noteWaiting(waiting time.Duration) { *r = append(*r, waiting) }

func TestReattachClearsWaitingAndRegistersActivityAtOnce(t *testing.T) {
	started := 0
	activity := &sessionActivity{
		enabled: true,
		start: func(ctx context.Context, _ time.Duration) (context.Context, func(), error) {
			started++
			return ctx, func() {}, nil
		},
		lost: func(error) {},
	}
	detached := time.Minute
	waits := &recordedWaits{}
	presence := &sessionPresence{
		detachedFor: func() time.Duration { return detached },
		files:       waits,
		activity:    activity,
	}
	presence.note(t.Context())

	detached = 0
	presence.note(t.Context())

	assert.Equal(t, recordedWaits{time.Minute, 0}, *waits)
	assert.Equal(t, 1, started)
	activity.close()
}
