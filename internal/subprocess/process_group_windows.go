package subprocess

import (
	"context"
	"os/exec"
	"strconv"
	"time"
)

func OwnProcessGroup(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		kill := exec.CommandContext( //nolint:gosec // Terminate only the child process tree we started.
			ctx,
			"taskkill.exe",
			"/T",
			"/F",
			"/PID",
			strconv.Itoa(cmd.Process.Pid),
		)
		if kill.Run() == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
}
