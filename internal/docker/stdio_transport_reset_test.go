package docker

import (
	"errors"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	resetStdoutText = "(stream to stdout)"
	resetPeerText   = "connection reset by peer"
)

func TestIsDialStdioResetRequiresExitErrorAndBothTexts(t *testing.T) {
	exited := &exec.ExitError{}
	both := "copy error (stream to stdout): read unix: " + resetPeerText

	cases := []struct {
		name   string
		err    error
		stderr string
		want   bool
	}{
		{name: "exit error with both texts", err: exited, stderr: both, want: true},
		{name: "stdout marker only", err: exited, stderr: resetStdoutText + " EOF"},
		{name: "reset text only", err: exited, stderr: "read: " + resetPeerText},
		{name: "stdin side reset", err: exited, stderr: "(stream to stdin): " + resetPeerText},
		{name: "empty stderr", err: exited},
		{name: "not an exit error", err: errors.New("start failed"), stderr: both},
		{name: "nil error", stderr: both},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, isDialStdioReset(tc.err, tc.stderr))
		})
	}
}
