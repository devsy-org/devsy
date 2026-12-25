package clierr

import (
	"context"
	"encoding/json"
	stderrs "errors"
	"fmt"
	"testing"

	"github.com/devsy-org/devsy/pkg/command"
	"github.com/stretchr/testify/assert"
	"go.uber.org/zap/zapcore"
)

func TestClassifyCancellation(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code Code
	}{
		{name: "canceled", err: context.Canceled, code: CodeCanceled},
		{name: "deadline", err: context.DeadlineExceeded, code: CodeDeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Classify(tc.err)
			if got.Code != tc.code || got.Message == "" || got.Hint == "" {
				t.Fatalf(
					"Classify(%v) = %+v, want code %q and actionable text",
					tc.err,
					got,
					tc.code,
				)
			}
		})
	}
}

const testRateLimited = "rate limited"

func TestClassifyDockerDaemonSurvivesOutputMasking(t *testing.T) {
	const marker = "cannot connect to the docker daemon"
	t.Setenv("DEVSY_TEST_DOCKER_TOKEN", marker)
	err := command.WrapCommandError([]byte(marker), stderrs.New("inspect failed"))
	got := Classify(fmt.Errorf("command failed: %w", err))
	if got.Code != CodeDockerDaemonUnreachable || got.Message != dockerDaemonUnavailableMessage {
		t.Fatalf("Classify masked Docker output = %+v", got)
	}
}

func TestClassify_NilReturnsNil(t *testing.T) {
	if got := Classify(nil); got != nil {
		t.Fatalf("Classify(nil) = %v, want nil", got)
	}
}

func TestClassify_Unknown(t *testing.T) {
	got := Classify(fmt.Errorf("kaboom"))
	if got.Code != CodeUnknown {
		t.Fatalf("Code = %q, want UNKNOWN", got.Code)
	}
	if got.Message != "kaboom" {
		t.Fatalf("Message = %q, want %q", got.Message, "kaboom")
	}
}

func TestClassify_RateLimited(t *testing.T) {
	got := Classify(fmt.Errorf("wrapped: %w", ErrRateLimited))
	if got.Code != CodeRateLimited {
		t.Fatalf("Code = %q, want %q", got.Code, CodeRateLimited)
	}
	if got.Message == "" {
		t.Fatal("rate-limited error produced empty message")
	}
}

func TestClassify_PreservesExistingCLIError(t *testing.T) {
	original := &CLIError{Code: CodeRateLimited, Message: "x"}
	got := Classify(original)
	if got.Code != original.Code || got.Message != original.Message {
		t.Fatalf("Classify lost fields from input CLIError: got %+v", got)
	}
}

func TestClassify_FindsWrappedCLIError(t *testing.T) {
	inner := &CLIError{Code: CodeRateLimited, Message: testRateLimited}
	wrapped := fmt.Errorf("unable to update: %w", fmt.Errorf("detect: %w", inner))
	got := Classify(wrapped)
	if got.Code != CodeRateLimited {
		t.Fatalf("Code = %q, want %q", got.Code, CodeRateLimited)
	}
	if got.Message != testRateLimited {
		t.Fatalf("Message = %q, want %q", got.Message, testRateLimited)
	}
}

func TestCLIError_UnwrapPreservesChain(t *testing.T) {
	sentinel := stderrs.New("sentinel")
	wrapped := fmt.Errorf("init: %w", sentinel)
	cliErr := Classify(wrapped)
	if !stderrs.Is(cliErr, sentinel) {
		t.Fatalf("errors.Is should find sentinel through CLIError chain")
	}
}

func TestClassify_RecoverableBuildFailure(t *testing.T) {
	got := Classify(Recoverable(fmt.Errorf("build image: boom")))
	if got.Code != CodeBuildFailedRecoverable {
		t.Fatalf("Code = %q, want %q", got.Code, CodeBuildFailedRecoverable)
	}
	if got.Message != "build image: boom" {
		t.Fatalf("Message = %q, want the original message", got.Message)
	}
}

func TestClassify_RecoverableThroughWrap(t *testing.T) {
	wrapped := fmt.Errorf(
		"start workspace: %w: %w",
		Recoverable(fmt.Errorf("build image: boom")),
		fmt.Errorf("agent exited"),
	)
	if got := Classify(wrapped); got.Code != CodeBuildFailedRecoverable {
		t.Fatalf("Code = %q, want %q", got.Code, CodeBuildFailedRecoverable)
	}
}

func TestRecoverable_NilStaysNil(t *testing.T) {
	if Recoverable(nil) != nil {
		t.Fatal("Recoverable(nil) should be nil")
	}
}

func TestNewPanic(t *testing.T) {
	got := NewPanic("boom")
	if got.Code != CodePanic {
		t.Fatalf("Code = %q, want %q", got.Code, CodePanic)
	}
	if got.Message == "" {
		t.Fatal("panic message should not be empty")
	}
}

func TestCLIError_MarshalJSONSnapshot(t *testing.T) {
	e := &CLIError{Code: CodeRateLimited, Message: testRateLimited}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	want := `{"code":"RATE_LIMITED","message":"rate limited"}`
	if string(b) != want {
		t.Fatalf("JSON mismatch.\n got: %s\nwant: %s", b, want)
	}
}

func TestCLIError_MarshalJSONIncludesHintAndContext(t *testing.T) {
	e := &CLIError{
		Code:    CodeUnknown,
		Message: dockerDaemonUnavailableMessage,
		Hint:    "Start Docker and retry.",
		Context: map[string]string{"context": "desktop-linux"},
	}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	want := `{"code":"UNKNOWN","message":"Docker daemon is unavailable.","hint":"Start Docker and retry.","context":{"context":"desktop-linux"}}` //nolint:lll // exact serialized envelope fixture
	if string(b) != want {
		t.Fatalf("JSON mismatch.\n got: %s\nwant: %s", b, want)
	}
}

func TestCLIError_LogObjectShape(t *testing.T) {
	enc := zapcore.NewMapObjectEncoder()
	e := &CLIError{Code: CodeRateLimited, Message: testRateLimited}
	if err := e.MarshalLogObject(enc); err != nil {
		t.Fatalf("MarshalLogObject: %v", err)
	}
	if len(enc.Fields) != 2 {
		t.Fatalf("wire object must be exactly {code, message}, got %v", enc.Fields)
	}
	if enc.Fields["code"] != string(CodeRateLimited) {
		t.Fatalf("code = %v, want %q", enc.Fields["code"], CodeRateLimited)
	}
	if enc.Fields["message"] != testRateLimited {
		t.Fatalf("message = %v", enc.Fields["message"])
	}
}

func TestClassifyDockerDaemonUnreachable(t *testing.T) {
	got := Classify(
		stderrs.New(
			"inspect container: Cannot connect to the Docker daemon at unix:///var/run/docker.sock",
		),
	)
	if got.Code != CodeDockerDaemonUnreachable {
		t.Fatalf("Code = %q, want %q", got.Code, CodeDockerDaemonUnreachable)
	}
	if got.Message != "Docker daemon is unavailable." || got.Hint == "" {
		t.Fatalf("unexpected actionable error: %+v", got)
	}
}

func TestClassifyWorkspaceNotFound(t *testing.T) {
	err := fmt.Errorf("%w for args: [nope]", ErrWorkspaceNotFound)

	classified := Classify(fmt.Errorf("resolve workspace: %w", err))

	assert.Equal(t, CodeWorkspaceNotFound, classified.Code)
	assert.Equal(t, "resolve workspace: workspace not found for args: [nope]", classified.Message)
	assert.NotEmpty(t, classified.Hint)
	assert.ErrorIs(t, classified, ErrWorkspaceNotFound)
}

func TestClassifyVersionListUnsupported(t *testing.T) {
	err := fmt.Errorf("list versions for local: %w", ErrVersionListUnsupported)

	assert.Equal(t, CodeVersionListUnsupported, Classify(err).Code)
}
