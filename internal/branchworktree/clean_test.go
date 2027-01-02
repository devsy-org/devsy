package branchworktree

import (
	"context"
	"errors"
	"testing"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/stretchr/testify/assert"
)

type failingExecutor struct{}

func (failingExecutor) Exec(context.Context, string, batch.Streams) error {
	return errors.New("unreachable")
}

func TestAgentTaskReasonKeepsWorkspaceWhenUnchecked(t *testing.T) {
	assert.Equal(t, "its agent tasks could not be checked",
		agentTaskReason(context.Background(), failingExecutor{}, "workspace"))
}
