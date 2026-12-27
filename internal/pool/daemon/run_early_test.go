//go:build !windows

package daemon

import (
	"context"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/stretchr/testify/require"
)

func TestRunResultArrivesBeforeTheWorkspaceIsRemoved(t *testing.T) {
	f := newFixture(t)
	removing, release := make(chan struct{}, 1), make(chan struct{})
	f.b.SetHook(func(ctx context.Context, call providertest.Call) {
		if call.Method == providertest.MethodReclaim {
			removing <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	})
	stop, result := f.start(t, 0)
	_, frames := openRun(t, f, runFrame)
	var closed frame
	for !closed.terminal() {
		closed = nextFrame(t, frames)
	}
	require.Equal(t, frameExit, closed.Type)
	require.Equal(t, string(engine.EndCompleted), closed.Reason)
	receive(t, removing)
	close(release)
	_, replay := openRun(t, f, runFrame)
	require.Equal(t, closed, readExit(t, replay))
	stop()
	require.NoError(t, receive(t, result))
}
