package clierr

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestClassifyNamesStartFailures(t *testing.T) {
	cases := map[string]Code{
		"write layer: no space left on device":                                  CodeDiskFull,
		`onCreateCommands: command "make" failed: exit status 2`:                CodeLifecycleCommandFailed,
		`exec: "docker": executable file not found in $PATH`:                    CodeDockerNotInstalled,
		"permission denied while trying to connect to the Docker daemon socket": CodeDockerPermissionDenied,
		"Bind for 0.0.0.0:3000 failed: port is already allocated":               CodePortInUse,
		"retrieve image a/b:c: MANIFEST_UNKNOWN: not found":                     CodeImageNotFound,
		"pull access denied for a/b, repository does not exist":                 CodeRegistryAuthFailed,
		"get image config: 401 Unauthorized":                                    CodeRegistryAuthFailed,
		"pull image: dial tcp: lookup ghcr.io: no such host":                    CodeRegistryUnreachable,
		"dial tcp 10.0.0.1:22: connect: connection refused":                     CodeUnknown,
	}
	for message, want := range cases {
		assert.Equal(t, want, Classify(errors.New(message)).Code, message)
	}
}

func TestRecoverableBuildFailureKeepsItsCodeAndNamesTheCause(t *testing.T) {
	got := Classify(Recoverable(errors.New("retrieve image a:b: manifest unknown")))
	assert.Equal(t, CodeBuildFailedRecoverable, got.Code)
	assert.Equal(t, string(CodeImageNotFound), got.Context["cause"])
}

func TestLifecycleFailureHintNamesTheRebuild(t *testing.T) {
	got := Classify(errors.New(`onCreateCommands: command "make" failed: exit status 2`))
	assert.Equal(t, CodeLifecycleCommandFailed, got.Code)
	assert.Contains(t, got.Hint, "--recreate")
	assert.NotContains(t, got.Hint, "then try again")
}
