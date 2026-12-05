// Package pooltest supplies local pool test fixtures.
package pooltest

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const ConfigPath = ".devcontainer/devcontainer.json"

func Checkout(t *testing.T, config string) (dir, commit string) {
	t.Helper()
	return CheckoutTree(t, map[string]string{ConfigPath: config}, nil)
}

func CheckoutTree(t *testing.T, files, links map[string]string) (dir, commit string) {
	t.Helper()
	dir, home := t.TempDir(), t.TempDir()
	git := func(cmd *exec.Cmd, input string) string {
		t.Helper()
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(input)
		cmd.Env = fixtureGitEnv(cmd.Environ(), home)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", cmd.Args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	ctx := t.Context()
	git(exec.CommandContext(ctx, "git", "init", "--initial-branch=main"), "")
	git(exec.CommandContext(ctx, "git", "fast-import", "--quiet"), checkoutCommit(files, links))
	git(exec.CommandContext(ctx, "git", "read-tree", "--reset", "-u", "HEAD"), "")
	return dir, git(exec.CommandContext(ctx, "git", "rev-parse", "HEAD"), "")
}

func fixtureGitEnv(env []string, home string) []string {
	env = slices.DeleteFunc(env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return strings.HasPrefix(strings.ToUpper(name), "GIT_") || strings.EqualFold(name, "HOME")
	})
	return append(
		env,
		"HOME="+home,
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_SYSTEM="+os.DevNull,
	)
}

func checkoutCommit(files, links map[string]string) string {
	var body strings.Builder
	body.WriteString(`commit refs/heads/main
committer Fixture <fixture@example.test> 1 +0000
data 7
initial
`)
	writeEntries(&body, "100644", files)
	writeEntries(&body, "120000", links)
	body.WriteByte('\n')
	return body.String()
}

func writeEntries(body *strings.Builder, mode string, entries map[string]string) {
	for _, path := range slices.Sorted(maps.Keys(entries)) {
		content := entries[path]
		fmt.Fprintf(body, "M %s inline %s\ndata %d\n%s\n", mode, path, len(content), content)
	}
}
