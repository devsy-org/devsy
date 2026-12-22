package provider

import (
	"os/exec"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestToEnvironmentKeepsInheritedValueForUnsetOption(t *testing.T) {
	t.Setenv("DOCKER_HOST", "unix:///custom.sock")
	printHost := func(option config.OptionValue) string {
		cmd := exec.Command("sh", "-c", `printf %s "$DOCKER_HOST"`)
		cmd.Env = ToEnvironment(nil, nil, map[string]config.OptionValue{"DOCKER_HOST": option}, nil)
		out, err := cmd.Output()
		require.NoError(t, err)
		return string(out)
	}

	require.Equal(t, "unix:///custom.sock", printHost(config.OptionValue{}))
	require.Equal(t, "", printHost(config.OptionValue{UserProvided: true}))
	require.Equal(t, "tcp://option:2375", printHost(config.OptionValue{Value: "tcp://option:2375"}))
}
