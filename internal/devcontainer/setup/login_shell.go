package setup

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func loginShell(ctx context.Context, name string) (string, error) {
	lookup, _, _ := strings.Cut(name, ":")
	path, err := exec.LookPath("getent")
	if err == nil {
		cmd := exec.CommandContext(ctx, "getent")
		cmd.Path = path
		cmd.Args = append(cmd.Args, "passwd", lookup)
		if out, err := cmd.Output(); err == nil {
			if shell := shellFromPasswd(string(out), lookup); shell != "" {
				return shell, nil
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	data, err := os.ReadFile("/etc/passwd")
	if err == nil {
		if shell := shellFromPasswd(string(data), lookup); shell != "" {
			return shell, nil
		}
	}
	return "", fmt.Errorf("cannot resolve login shell for %q", lookup)
}

func shellFromPasswd(data, name string) string {
	for line := range strings.SplitSeq(data, "\n") {
		fields := strings.Split(line, ":")
		if len(fields) >= 7 && (fields[0] == name || fields[2] == name) {
			return fields[6]
		}
	}
	return ""
}
