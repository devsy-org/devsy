package workspace

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestProbeEnvWithRunnerAppliesContainerEnvFile(t *testing.T) {
	const pathName = "PATH"
	run := func(_ context.Context, args []string, _ io.Reader, stdout, _ io.Writer) error {
		if slices.Contains(args, "cat /proc/self/environ") {
			_, err := io.WriteString(
				stdout,
				pathName+"=/usr/bin\x00KEPT=probed\x00SHARED=probed\x00",
			)
			return err
		}
		_, err := io.WriteString(stdout, `{"env":{"PATH":"/image","SHARED":"saved","TOKEN":"t"}}`)
		return err
	}

	env := probeEnvWithRunner(context.Background(), ContainerTarget{ContainerID: "c"}, "", run)

	assert.Equal(t, map[string]string{
		pathName: "/usr/bin", "KEPT": "probed", "SHARED": "saved", "TOKEN": "t",
	}, env)
}

func TestProbeEnvWithRunnerWithoutContainerEnvFile(t *testing.T) {
	run := func(context.Context, []string, io.Reader, io.Writer, io.Writer) error {
		return errors.New("no such file")
	}

	env := probeEnvWithRunner(context.Background(), ContainerTarget{ContainerID: "c"}, "none", run)

	assert.Empty(t, env)
}
