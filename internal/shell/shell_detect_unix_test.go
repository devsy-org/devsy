//go:build !windows

package shell

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type shellStub struct {
	name string
	body string
	mode os.FileMode
}

type shellDetectionCase struct {
	name, user, shell string
	unsetShell        bool
	stubs             []shellStub
	want              []string
}

func shellDetectionCases(exe string) []shellDetectionCase {
	const (
		executable = 0o755
		bashName   = "bash"
		getentName = "getent"
		custom     = "/custom/shell"
		exitOK     = "exit 0"
		// A valid record with a failing status must still be refused.
		failingGetent = "printf '%s\\n' 'user:x:10:10:User:/home/user:/usr/bin/zsh'; exit 1"
	)
	bash := shellStub{bashName, exitOK, executable}
	sh := shellStub{"sh", exitOK, executable}
	getent := shellStub{
		getentName,
		`printf '%s\n' 'user:x:10:10:User:/home/user:/usr/bin/zsh'`,
		executable,
	}
	return []shellDetectionCase{
		{"getent wins", "", custom, false, []shellStub{getent, bash, sh}, []string{"zsh"}},
		{
			"getent fails",
			"",
			custom,
			false,
			[]shellStub{{getentName, failingGetent, executable}, bash, sh},
			[]string{custom},
		},
		{"empty shell", "", "", false, nil, []string{""}},
		{"bash fallback", "", "", true, []shellStub{bash, sh}, []string{bashName}},
		{"sh fallback", "", "", true, []shellStub{sh}, []string{"sh"}},
		{"internal fallback", "", "", true, nil, []string{exe, "internal", "sh"}},
		{
			"malformed getent",
			"",
			custom,
			false,
			[]shellStub{{getentName, "printf garbage", executable}},
			[]string{custom},
		},
		{"unknown user", "no-such-user-xyz", custom, false, []shellStub{getent}, []string{custom}},
		{
			"non-executable bash",
			"",
			"",
			true,
			[]shellStub{{bashName, exitOK, 0o644}, sh},
			[]string{"sh"},
		},
	}
}

func TestGetShellDetection(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	for _, tt := range shellDetectionCases(exe) {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			t.Setenv("SHELL", tt.shell)
			if tt.unsetShell {
				require.NoError(t, os.Unsetenv("SHELL"))
			}
			for _, stub := range tt.stubs {
				require.NoError(
					t,
					os.WriteFile(
						filepath.Join(dir, stub.name),
						[]byte("#!/bin/sh\n"+stub.body+"\n"),
						stub.mode,
					),
				)
			}
			got, err := GetShell(tt.user)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
