package status

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunReportsASkippedOperationAsSkipped(t *testing.T) {
	recorder := &recordingReporter{}
	skip := NewSkip("kept")

	err := Run(context.Background(), recorder, Operation{},
		func(context.Context) error { return skip })

	require.ErrorIs(t, err, ErrSkipped)
	require.Len(t, recorder.events, 2)
	assert.Equal(t, StateSkipped, recorder.events[1].State)
	assert.Nil(t, recorder.events[1].Error)
}
