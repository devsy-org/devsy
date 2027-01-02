package agentprobe

import (
	"context"
	"errors"
	"testing"

	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/stretchr/testify/assert"
)

type fake struct {
	reply *agenttask.Reply
}

func (f fake) Exec(_ context.Context, _ string, streams batch.Streams) error {
	if f.reply == nil {
		return errors.New("not available inside a workspace")
	}
	return agenttask.WriteReply(streams.Stdout, *f.reply)
}

func TestWorkingNamesTheRunningTaskOnly(t *testing.T) {
	tasks := []*agenttask.State{
		{Name: "old", Status: agenttask.StatusDone},
		{Name: "busy", Status: agenttask.StatusRunning},
	}
	assert.Equal(t, "busy", Working(t.Context(), fake{reply: &agenttask.Reply{Tasks: tasks}}, "ws"))
	assert.Empty(t, Working(t.Context(), fake{reply: &agenttask.Reply{Tasks: tasks[:1]}}, "ws"))
	assert.Empty(t, Working(t.Context(), fake{}, "ws"))
	assert.Empty(t, Working(t.Context(), nil, "ws"))
}

type failsAfterReply struct{ fake }

func (f failsAfterReply) Exec(ctx context.Context, id string, streams batch.Streams) error {
	if err := f.fake.Exec(ctx, id, streams); err != nil {
		return err
	}
	return context.DeadlineExceeded
}

func TestActiveTaskIsUnknownWhenTheCommandFails(t *testing.T) {
	done := &agenttask.Reply{Tasks: []*agenttask.State{{Name: "old", Status: agenttask.StatusDone}}}
	_, err := ActiveTask(t.Context(), failsAfterReply{fake{reply: done}}, "ws")
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}
