package opener

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRunWithinStopsWaitingForAStuckLauncher(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()

	err := runWithin(ctx, func() error {
		<-release
		return nil
	})

	require.ErrorIs(t, err, context.DeadlineExceeded)
}
