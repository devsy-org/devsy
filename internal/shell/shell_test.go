package shell

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"mvdan.cc/sh/v3/interp"
)

func TestRunEmulatedShell_KillExecutesRealBinary(t *testing.T) {
	pid := os.Getpid()
	cmd := fmt.Sprintf("kill -0 %d", pid)

	var stdout, stderr bytes.Buffer
	err := RunEmulatedShell(context.Background(), &CommandRunner{
		Command: cmd,
		Stdout:  &stdout,
		Stderr:  &stderr,
		Environ: os.Environ(),
	})
	if err != nil {
		t.Fatalf(
			"kill -0 on own PID should succeed, got error: %v\nstderr: %s",
			err,
			stderr.String(),
		)
	}
}

func TestRunEmulatedShell_ParseError(t *testing.T) {
	err := RunEmulatedShell(
		context.Background(),
		&CommandRunner{
			Command: "if then fi (((( broken syntax",
			Stdout:  &bytes.Buffer{},
			Stderr:  &bytes.Buffer{},
			Environ: os.Environ(),
		},
	)
	if err == nil {
		t.Fatal("expected parse error for malformed command, got nil")
	}
	if !strings.Contains(err.Error(), "parse shell command") {
		t.Fatalf("expected 'parse shell command' error, got: %v", err)
	}
}

func TestRunEmulatedShell_DevNullRedirect(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := RunEmulatedShell(
		context.Background(),
		&CommandRunner{
			Command: "echo suppressed > /dev/null; echo visible",
			Stdout:  &stdout,
			Stderr:  &stderr,
			Environ: os.Environ(),
		},
	)
	if err != nil {
		t.Fatalf("expected nil error, got: %v\nstderr: %s", err, stderr.String())
	}
	if stdout.String() != "visible\n" {
		t.Fatalf("expected only 'visible' on stdout, got: %q", stdout.String())
	}
}

func TestRunEmulatedShell_NilEnvFallsBackToSystem(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := RunEmulatedShell(
		context.Background(),
		&CommandRunner{
			Command: "echo $HOME",
			Stdout:  &stdout,
			Stderr:  &stderr,
			Environ: nil,
		},
	)
	if err != nil {
		t.Fatalf("expected nil error, got: %v\nstderr: %s", err, stderr.String())
	}
	home := os.Getenv("HOME")
	if home == "" {
		t.Skip("HOME not set, cannot verify env fallback")
	}
	if !strings.Contains(stdout.String(), home) {
		t.Fatalf("expected stdout to contain HOME=%q, got: %q", home, stdout.String())
	}
}

func TestRunEmulatedShell_EmptyEnvIsNotReplacedBySystem(t *testing.T) {
	t.Setenv("DEVSY_SHELL_TEST_MARKER", "from-system")
	var stdout, stderr bytes.Buffer
	runner := &CommandRunner{
		Command: "echo \"[${DEVSY_SHELL_TEST_MARKER-unset}]\"",
		Stdout:  &stdout,
		Stderr:  &stderr,
		Environ: []string{},
	}
	err := RunEmulatedShell(context.Background(), runner)
	if err != nil {
		t.Fatalf("expected nil error, got: %v\nstderr: %s", err, stderr.String())
	}
	if stdout.String() != "[unset]\n" {
		t.Fatalf("expected the empty environment to stay empty, got: %q", stdout.String())
	}
	if runner.Environ == nil || len(runner.Environ) != 0 {
		t.Fatalf("expected Environ to stay empty and non-nil, got: %#v", runner.Environ)
	}
}

// A handler that reports a zero exit status makes the interpreter panic when
// the command is not negated.
func TestRunEmulatedShell_ZeroExitStatusFromHandlerPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected the interpreter to panic on a zero exit status")
		}
	}()
	_ = RunEmulatedShell(context.Background(), &CommandRunner{
		Command: "external-command",
		Stdout:  &bytes.Buffer{},
		Stderr:  &bytes.Buffer{},
		Environ: os.Environ(),
		ExecHandler: func(context.Context, []string) error {
			return interp.ExitStatus(0)
		},
	})
}

// Negation turns the zero status into 1 but keeps the handler's error, so Run
// returns ExitStatus(0) and RunEmulatedShell must report success for it.
func TestRunEmulatedShell_NegatedZeroExitStatusFromHandlerIsNotAnError(t *testing.T) {
	err := RunEmulatedShell(context.Background(), &CommandRunner{
		Command: "! external-command",
		Stdout:  &bytes.Buffer{},
		Stderr:  &bytes.Buffer{},
		Environ: os.Environ(),
		ExecHandler: func(context.Context, []string) error {
			return interp.ExitStatus(0)
		},
	})
	if err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
}
