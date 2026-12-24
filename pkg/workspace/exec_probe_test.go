package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUserShellScriptRunsTheLoginShellFromPasswd(t *testing.T) {
	if runtime.GOOS == execTestWindowsOS {
		t.Skip("the probe script runs inside Linux containers")
	}
	bin := t.TempDir()
	fakeShell := filepath.Join(bin, "fancyshell")
	writeScript := func(path, body string) {
		//nolint:gosec // the test needs an executable stand-in
		require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700))
	}
	writeScript(fakeShell, `echo "fancyshell $*"`)

	const want = "probed\n"
	tests := map[string]struct {
		loginShell string
		want       string
	}{
		"login shell":   {fakeShell, "fancyshell -lic echo probed\n"},
		"no login":      {"/usr/sbin/nologin", want},
		"missing shell": {filepath.Join(bin, "absent"), want},
		"unset shell":   {"", want},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			writeScript(filepath.Join(bin, "getent"),
				"echo 'dev:x:1000:1000::/home/dev:"+test.loginShell+"'")
			script := userShellScript("-lic", "echo probed")
			//nolint:gosec // script built from constants
			cmd := exec.CommandContext(t.Context(), "sh", "-c", script)
			cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + bin}

			out, err := cmd.Output()

			require.NoError(t, err)
			assert.Equal(t, test.want, string(out))
		})
	}
}
