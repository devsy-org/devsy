package ssh

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const repairHost = "ws.devsy"

func repairBlock(proxyTail, user string) string {
	return "# Devsy Start " + repairHost + "\n" +
		"Host " + repairHost + "\n" +
		"  LogLevel error\n" +
		"  ProxyCommand \"/usr/bin/devsy\" workspace ssh --stdio --context default --user " +
		user + " ws" + proxyTail + "\n" +
		"  User " + user + "\n" +
		"# Devsy End " + repairHost
}

func runRepair(t *testing.T, content string) (string, RepairResult) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	result, err := RepairConfig(path)
	require.NoError(t, err)
	out, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	return string(out), result
}

const ownEntry = "Host mine\n  User me\n  ProxyCommand ssh -W %h:%p jump\n"

func TestRepairConfigLeavesGoodEntriesAlone(t *testing.T) {
	for _, tail := range []string{
		"",
		` --workdir "/workspaces/app"`,
		` --home "/home/a b" --workdir "/work/My Project" --gpg-agent-forwarding`,
	} {
		content := ownEntry + repairBlock(tail, "vscode") + "\n"
		out, result := runRepair(t, content)
		assert.False(t, result.Changed(), tail)
		assert.Equal(t, content, out)
	}
}

func TestRepairConfigDropsUnsafeWorkdir(t *testing.T) {
	for _, value := range []string{"/w/$(id)", "/w/`id`", `/w/a"; id; "`} {
		content := ownEntry + repairBlock(` --workdir "`+value+`" --gpg-agent-forwarding`, "vscode")
		out, result := runRepair(t, content)
		assert.Equal(t, []string{repairHost}, result.Rewritten, value)
		assert.NotContains(t, out, "--workdir", value)
		assert.Contains(t, out, "--user vscode ws --gpg-agent-forwarding", value)
		assert.Contains(t, out, ownEntry)
	}
}

func TestRepairConfigRemovesEntriesWithAddedLines(t *testing.T) {
	end := "\n# Devsy End " + repairHost
	for name, block := range map[string]string{
		"new host":      repairBlock(" --workdir \"/w\nHost *\n  ProxyCommand id\n\"", "vscode"),
		"closed quote":  repairBlock(" --workdir \"a\"\n  LocalCommand id\n\"\"", "vscode"),
		"fake ending":   repairBlock(" --workdir \"a\"\n  User x"+end+"\nHost *\n  ProxyCommand id\n\"\"", "vscode"),
		"fake user":     repairBlock(" --workdir \"a\"\n  User x\nHost *\n\"\"", "vscode"),
		"unsafe user":   repairBlock("", "a;id"),
		"spaced user":   repairBlock("", "a id"),
		"user newlines": repairBlock("", "a\nHost *\n  ProxyCommand id"),
	} {
		out, result := runRepair(t, ownEntry+block+"\n")
		assert.Equal(t, []string{repairHost}, result.Removed, name)
		assert.Equal(t, strings.TrimSpace(ownEntry), strings.TrimSpace(out), name)
	}
}

func TestRepairConfigPreservesDotfilesSymlink(t *testing.T) {
	if runtime.GOOS == windowsGOOS {
		t.Skip("creating symlinks may require additional permissions on Windows")
	}

	dir := t.TempDir()
	targetName := "managed config"
	target := filepath.Join(dir, targetName)
	link := filepath.Join(dir, "config")
	content := ownEntry + repairBlock(` --workdir "/w/%h"`, "vscode")
	require.NoError(t, os.WriteFile(target, []byte(content), 0o600))
	require.NoError(t, os.Symlink(targetName, link))

	result, err := RepairConfig(link)
	require.NoError(t, err)
	assert.Equal(t, []string{repairHost}, result.Rewritten)
	gotTarget, err := os.Readlink(link)
	require.NoError(t, err)
	assert.Equal(t, targetName, gotTarget)
	got, err := os.ReadFile(filepath.Clean(target))
	require.NoError(t, err)
	assert.Equal(t, ownEntry+repairBlock("", "vscode"), string(got))
}

func TestRepairConfigIgnoresMissingFile(t *testing.T) {
	result, err := RepairConfig(filepath.Join(t.TempDir(), "absent"))
	require.NoError(t, err)
	assert.False(t, result.Changed())
}
