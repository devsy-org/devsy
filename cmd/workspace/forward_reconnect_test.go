package workspace

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReconnectForwards(t *testing.T) {
	refused := errors.New("refused")
	tests := map[string]struct {
		lost []bool
		errs []error
		want error
	}{
		"first attempt failure is final": {[]bool{false}, []error{refused}, refused},
		"reconnects after a loss": {
			[]bool{true, false, false}, []error{refused, refused, nil}, nil,
		},
		"ends with a stopped workspace": {
			[]bool{true, false},
			[]error{refused, clierr.ErrWorkspaceNotRunning},
			clierr.ErrConnectionLost,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			calls := 0
			err := reconnectForwards(t.Context(), resumeRetry{giveUp: time.Minute},
				func(_ context.Context, state *forwardAttempt) error {
					state.lost.Store(tt.lost[calls])
					calls++
					return tt.errs[calls-1]
				})
			require.ErrorIs(t, err, tt.want)
			assert.Equal(t, len(tt.errs), calls)
		})
	}
}

func TestReconnectForwardsBoundsASetupThatHangs(t *testing.T) {
	calls := 0
	err := reconnectForwards(t.Context(), resumeRetry{giveUp: 600 * time.Millisecond},
		func(ctx context.Context, state *forwardAttempt) error {
			calls++
			if calls == 1 {
				state.lost.Store(true)
				return nil
			}
			<-ctx.Done()
			return nil
		})
	require.ErrorIs(t, err, clierr.ErrConnectionLost)
}
