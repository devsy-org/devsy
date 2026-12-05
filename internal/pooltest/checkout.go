// Package pooltest supplies local pool test fixtures.
package pooltest

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

const ConfigPath = ".devcontainer/devcontainer.json"

func Checkout(t *testing.T, config string) (dir, commit string) {
	t.Helper()
	dir = t.TempDir()
	git := func(cmd *exec.Cmd, input string) string {
		t.Helper()
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", cmd.Args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	ctx := t.Context()
	git(exec.CommandContext(ctx, "git", "init", "--initial-branch=main"), "")
	git(
		exec.CommandContext(ctx, "git", "fast-import", "--quiet"),
		fmt.Sprintf(`commit refs/heads/main
committer Fixture <fixture@example.test> 1 +0000
data 7
initial
M 100644 inline %s
data %d
%s

`, ConfigPath, len(config), config),
	)
	git(exec.CommandContext(ctx, "git", "read-tree", "--reset", "-u", "HEAD"), "")
	return dir, git(exec.CommandContext(ctx, "git", "rev-parse", "HEAD"), "")
}
