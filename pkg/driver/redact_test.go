package driver

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRedactArgs(t *testing.T) {
	args := []string{
		"-e", "A=secret", "--env", "B=secret", "--build-arg", "C=secret",
		"-e=D=secret", "--env=E=secret", "--build-arg=F=secret",
		"--env", "PASSTHROUGH", "--label=G=visible", "-eI=secret", "--env=H=secret",
	}
	require.Equal(t,
		"-e A=**** --env B=**** --build-arg C=**** "+
			"-e=D=**** --env=E=**** --build-arg=F=**** "+
			"--env PASSTHROUGH --label=G=visible -eI=**** --env=H=****",
		RedactArgs(args))
	require.Equal(t, "A=secret", args[1])
	require.Equal(t, "run -e", RedactArgs([]string{"run", "-e"}))
}
