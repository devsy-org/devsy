package compare

import (
	"os"
	"strings"
	"testing"
)

func TestFailureReasonTakesTheErrorLine(t *testing.T) {
	tail := &tailWriter{}
	tail.record(true)
	_, _ = tail.Write([]byte("starting\nError: no default provider found\nexit\n"))
	if got := tail.failureReason(); got != "no default provider found" {
		t.Fatalf("reason = %q", got)
	}
}

func TestMissingAgentIsNamed(t *testing.T) {
	got := Agent{Name: "claude"}.exited(exitCommandNotFound)
	want := "agent not installed in this workspace (command not found)"
	if got.state != StateFailed || got.text != want {
		t.Fatalf("outcome = %+v", got)
	}
}

func TestUpNamesTheChosenProvider(t *testing.T) {
	extra := upExtra(Options{Provider: "docker"})
	if len(extra) != 1 || extra[0] != "--provider=docker" {
		t.Fatalf("extra = %v", extra)
	}
}

func TestFailureReasonReadsRealUpOutput(t *testing.T) {
	output, err := os.ReadFile("testdata/up-failed-json.log")
	if err != nil {
		t.Fatal(err)
	}
	tail := &tailWriter{}
	tail.record(true)
	_, _ = tail.Write(output)
	reason := tail.failureReason()
	if !strings.HasPrefix(reason, "start workspace: build image: ") ||
		!strings.HasSuffix(reason, "requested access to the resource is denied") {
		t.Fatalf("reason = %q", reason)
	}
}
