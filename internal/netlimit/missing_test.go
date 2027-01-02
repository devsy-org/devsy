package netlimit

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIgnoreMissingOnlyIgnoresWhatDockerDoesNotHave(t *testing.T) {
	for _, message := range []string{
		"Error response from daemon: No such container: proxy",
		"Error response from daemon: network devsy-limit not found",
	} {
		require.NoError(t, ignoreMissing(errors.New(message)), message)
	}
	for _, message := range []string{
		"docker rm: run provider command: exit status 127: sh: docker: not found",
		"bash: docker: command not found",
		"ssh: connect to host: Connection refused",
	} {
		require.Error(t, ignoreMissing(errors.New(message)), message)
	}
}
