//go:build linux || darwin || unix

package gpg

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const recordCall = `#!/bin/sh
echo "${0##*/} $*" >> "$CALL_LOG"
`

func fakeCommands(t *testing.T, names ...string) string {
	t.Helper()
	bin := t.TempDir()
	for _, name := range names {
		//nolint:gosec // the fake command must be executable
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(recordCall), 0o700))
	}
	callLog := filepath.Join(bin, "calls")
	t.Setenv("PATH", bin)
	t.Setenv("CALL_LOG", callLog)
	return callLog
}

func runAs(t *testing.T, uid int) {
	t.Helper()
	original := effectiveUID
	effectiveUID = func() int { return uid }
	t.Cleanup(func() { effectiveUID = original })
}

func forwardedSocket(t *testing.T) *GPGConf {
	t.Helper()
	path := filepath.Join(shortSocketDir(t), "S.gpg-agent")
	listener, err := listenUnixSocket(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	return &GPGConf{SocketPath: path}
}

func TestRemoteSocketSetupAsRootNeedsNoSudo(t *testing.T) {
	g := forwardedSocket(t)
	callLog := fakeCommands(t, "mkdir", "chown")
	runAs(t, 0)

	require.NoError(t, g.SetupRemoteSocketDirTree())
	require.NoError(t, g.claimForwardedSocket(context.Background()))

	calls := readConf(t, callLog)
	assert.Contains(t, calls, "mkdir -p /run/user/")
	assert.Contains(t, calls, "chown -R ")
	assert.Contains(t, calls, g.SocketPath)
}

func TestRemoteSocketSetupAsNonRootUsesSudo(t *testing.T) {
	g := forwardedSocket(t)
	callLog := fakeCommands(t, "sudo")
	runAs(t, 1000)

	require.NoError(t, g.SetupRemoteSocketDirTree())
	require.NoError(t, g.claimForwardedSocket(context.Background()))

	calls := readConf(t, callLog)
	assert.Contains(t, calls, "sudo mkdir -p /run/user/")
	assert.Contains(t, calls, "sudo chown -R ")
	assert.Contains(t, calls, " "+g.SocketPath+"\n")
}
