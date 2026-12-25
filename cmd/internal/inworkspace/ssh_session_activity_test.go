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
