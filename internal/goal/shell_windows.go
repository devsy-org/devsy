//go:build windows

package goal

import (
	"context"
	"os/exec"
	"strconv"
)

func ownProcessGroup(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		pid := strconv.Itoa(cmd.Process.Pid)
		//nolint:gosec // taskkill with the process id of the command this run started
		return exec.CommandContext(context.Background(), "taskkill", "/T", "/F", "/PID", pid).Run()
	}
}
