package docker

import (
	"fmt"
	"testing"

	"github.com/devsy-org/devsy/internal/devcontainer/build"
	"github.com/stretchr/testify/require"
)

func TestRedactBuildSecretsMasksBuildArguments(t *testing.T) {
	options := &build.BuildOptions{
		BuildArgs: map[string]string{"NPM_AUTH": "literal-token"},
		CliOpts:   []string{"--build-arg=OTHER=literal-token"},
	}
	require.NotContains(t, fmt.Sprintf("%+v", redactBuildSecrets(options)), "literal-token")
	require.Equal(t, "literal-token", options.BuildArgs["NPM_AUTH"])
	require.Equal(t, "--build-arg=OTHER=literal-token", options.CliOpts[0])
}
