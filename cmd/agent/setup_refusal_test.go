package agent

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/batch"
	cliflags "github.com/devsy-org/devsy/internal/flags"
)

type refusingWorkspaces struct{ err error }

func (r refusingWorkspaces) Exec(_ context.Context, _ string, streams batch.Streams) error {
	_, _ = io.WriteString(streams.Stderr, "setup run has not passed\n")
	return r.err
}

func TestSetupRefusalKeepsItsReason(t *testing.T) {
	exit := exec.CommandContext(t.Context(), "false").Run()
	if _, ok := errors.AsType[*exec.ExitError](exit); !ok {
		t.Fatalf("fixture must exit with an error: %v", exit)
	}
	c := &client{
		workspaces: refusingWorkspaces{err: exit},
		setup:      cliflags.SetupGate{Run: "run"},
	}
	err := c.raw(t.Context(), call{workspace: "demo"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "setup run has not passed") {
		t.Fatalf("want the refusal reason, got %v", err)
	}
	_, wrapped := errors.AsType[*exec.ExitError](err)
	if wrapped {
		t.Fatal("a wrapped exit error is returned without printing the reason")
	}
}
