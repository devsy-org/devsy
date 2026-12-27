package devcontainer

import (
	"context"
	"testing"

	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReportedPhaseFailsWhenTheContainerReportsAnError(t *testing.T) {
	reporter := &status.MemoryReporter{}
	sent := &config.Result{Error: "postCreateCommand failed"}

	result, err := runReportedPhase(
		context.Background(),
		reporter,
		status.PhaseRunningLifecycleHook,
		func(context.Context) (*config.Result, error) { return sent, nil },
	)

	require.NoError(t, err)
	assert.Same(t, sent, result)
	events := reporter.Events()
	require.NotEmpty(t, events)
	assert.Equal(t, status.StateFailed, events[len(events)-1].State)
}
