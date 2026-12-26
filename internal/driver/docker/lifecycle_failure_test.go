package docker

import (
	"context"
	"errors"
	"os/exec"
	"testing"

	"github.com/devsy-org/devsy/internal/docker"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDockerFailureCarriesItsLastLineAndNoExitCode(t *testing.T) {
	exitErr := exec.CommandContext(t.Context(), "sh", "-c", "exit 1").Run()
	require.Error(t, exitErr)

	tail := &outputTail{limit: outputTailBytes}
	_, _ = tail.Write([]byte("6f43afdfc413: Waiting\nserver gave HTTP response to HTTPS client\n"))

	err := describeDockerFailure("push", exitErr, tail.lastLine())
	_, passesThrough := errors.AsType[*exec.ExitError](err)
	assert.False(t, passesThrough)
	assert.EqualError(t, err,
		"docker push: exit status 1: server gave HTTP response to HTTPS client")
}

func TestDockerFailureWithoutOutputStillSaysWhichCommand(t *testing.T) {
	exitErr := exec.CommandContext(t.Context(), "sh", "-c", "exit 3").Run()
	require.Error(t, exitErr)

	err := describeDockerFailure("tag", exitErr, (&outputTail{limit: 8}).lastLine())
	assert.EqualError(t, err, "docker tag: exit status 3")
}

func TestOutputTailKeepsOnlyTheEnd(t *testing.T) {
	tail := &outputTail{limit: 8}
	_, _ = tail.Write([]byte("first line\nlast"))
	assert.Equal(t, "last", tail.lastLine())
}

func TestCanceledDockerCommandStillReportsTheCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	d := &dockerDriver{Docker: &docker.DockerHelper{DockerCommand: "sh"}}
	err := d.runLoggedDockerCommand(ctx, "push", []string{"-c", "exit 1"})
	assert.ErrorIs(t, err, context.Canceled)
}

func TestOtherDockerErrorsPassUnchanged(t *testing.T) {
	cause := errors.New("docker not found")
	assert.Equal(t, cause, describeDockerFailure("push", cause, ""))
	assert.NoError(t, describeDockerFailure("push", nil, ""))
}
