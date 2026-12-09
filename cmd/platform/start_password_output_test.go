package platform

import (
	"context"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	platformflags "github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/pkg/flags/names"
	"github.com/devsy-org/devsy/pkg/hash"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
)

// The "&" and "=" make the URL-escaped form differ from the raw value, so both are checked.
const (
	canaryPassword  = "s4-canary&pw=1" //nolint:gosec // test canary
	canaryHost      = "platform.example.com"
	loginBannerMark = "LOGIN"
	goosWindows     = "windows"
)

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	require.NoError(t, err)

	original := os.Stderr
	os.Stderr = writer
	done := make(chan string)
	go func() {
		data, _ := io.ReadAll(reader)
		done <- string(data)
	}()

	func() {
		defer func() {
			os.Stderr = original
			_ = writer.Close()
		}()
		fn()
	}()

	out := <-done
	_ = reader.Close()
	return out
}

func requirePasswordAbsent(t *testing.T, text string) {
	t.Helper()
	assert.NotContains(t, text, canaryPassword)
	assert.NotContains(t, text, url.QueryEscape(canaryPassword))
}

func TestRemoteSuccessMessageOmitsPassword(t *testing.T) {
	cmd := &StartCmd{Password: canaryPassword}
	out := captureStderr(t, func() { cmd.printRemoteSuccessMessage(canaryHost) })
	require.Contains(t, out, loginBannerMark)
	requirePasswordAbsent(t, out)
}

func TestDevsyRouterSuccessMessageOmitsPassword(t *testing.T) {
	cmd := &StartCmd{Password: canaryPassword, NoLogin: true}
	var err error
	out := captureStderr(t, func() { err = cmd.successDevsyRouter(canaryHost) })
	require.NoError(t, err)
	require.Contains(t, out, loginBannerMark)
	requirePasswordAbsent(t, out)
}

func TestLocalSuccessMessageOmitsPassword(t *testing.T) {
	out := captureStderr(t, func() { printLocalSuccessMessage("https://localhost:9898") })
	require.Contains(t, out, loginBannerMark)
	requirePasswordAbsent(t, out)
}

func TestDockerSuccessMessageOmitsPassword(t *testing.T) {
	out := captureStderr(t, func() { PrintSuccessMessageDockerInstall(canaryHost) })
	require.Contains(t, out, loginBannerMark)
	requirePasswordAbsent(t, out)
}

// The Docker banner must not point at the Kubernetes-only reset command, which cannot reach a
// Docker deployment, and must name a recovery command that the start command really accepts.
func TestDockerBannerRecoveryHintTargetsDocker(t *testing.T) {
	out := captureStderr(t, func() { PrintSuccessMessageDockerInstall(canaryHost) })
	assert.NotContains(t, out, "user reset-password")
	assert.Contains(t, out, "devsy platform start --docker --upgrade --password")
	assert.Contains(t, out, "Repeat your original install options")
	assert.Contains(t, out, "Not verified", "banner must not promise an unverified reset")
	assert.NotContains(t, out, "To set a new password")
	for _, name := range []string{names.DockerImage, names.Version, names.DockerArg, names.NoTunnel} {
		assert.Contains(t, out, "--"+name)
	}

	startFlags := NewStartCmd(&platformflags.GlobalFlags{}).Flags()
	for _, name := range []string{names.Docker, names.Upgrade, names.Password} {
		assert.NotNil(t, startFlags.Lookup(name), "start has no --%s flag", name)
	}
}

// The recovery command stops and removes the old container and starts a new one that carries
// the new password hash, without logging the hash or the password.
func TestDockerUpgradeRecreatesContainerWithNewPassword(t *testing.T) {
	if runtime.GOOS == goosWindows {
		t.Skip("uses a shell script as a fake docker binary")
	}
	binDir := t.TempDir()
	calls := filepath.Join(binDir, "calls.txt")
	stub := []byte("#!/bin/sh\necho \"$@\" >> \"" + calls + "\"\nexit 0\n")
	dockerBin := filepath.Join(binDir, "docker")
	require.NoError(t, os.WriteFile(dockerBin, stub, 0o700)) //nolint:gosec // test stub
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	observed := log.InitTestObserved(t, zapcore.DebugLevel)

	cmd := &StartCmd{Docker: true, Upgrade: true, Password: canaryPassword}
	ctx := context.Background()
	containerID, err := cmd.resetExistingContainer(ctx, "old-container")
	require.NoError(t, err)
	assert.Empty(t, containerID, "upgrade must force a fresh container")
	_, err = cmd.runInDocker(ctx, "devsy-test")
	require.NoError(t, err)

	recorded, err := os.ReadFile(calls) //nolint:gosec // test temp file
	require.NoError(t, err)
	assert.Contains(t, string(recorded), "stop old-container")
	assert.Contains(t, string(recorded), "rm old-container")
	assert.Contains(t, string(recorded), "ADMIN_PASSWORD_HASH="+hash.String(canaryPassword))

	for _, entry := range observed.All() {
		requirePasswordAbsent(t, entry.Message)
		assert.NotContains(t, entry.Message, hash.String(canaryPassword))
	}
}

func TestLoginUIDoesNotLogPassword(t *testing.T) {
	observed := log.InitTestObserved(t, zapcore.DebugLevel)

	var opened string
	original := openLoginURL
	t.Cleanup(func() { openLoginURL = original })
	openLoginURL = func(target string) error {
		opened = target
		return nil
	}

	cmd := &StartCmd{Password: canaryPassword}
	require.NoError(t, cmd.loginUI("https://"+canaryHost))

	// The browser still receives the credentials so the UI login keeps working.
	assert.Contains(t, opened, url.QueryEscape(canaryPassword))

	require.NotZero(t, observed.Len())
	for _, entry := range observed.All() {
		var line strings.Builder
		line.WriteString(entry.Message)
		for key, value := range entry.ContextMap() {
			line.WriteString(" " + key + "=")
			if text, ok := value.(string); ok {
				line.WriteString(text)
			}
		}
		requirePasswordAbsent(t, line.String())
		assert.NotContains(t, line.String(), "password=")
	}
}

func TestRedactDockerArgsMasksPasswordHash(t *testing.T) {
	passwordHash := hash.String(canaryPassword)
	cmd := &StartCmd{
		Password:   canaryPassword,
		DockerArgs: []string{"--env=ADMIN_PASSWORD_HASH=" + passwordHash, "--rm"},
	}
	args := cmd.dockerRunArgs("devsy-test")
	require.Contains(t, strings.Join(args, " "), passwordHash, "docker must still receive the hash")

	redacted := strings.Join(redactDockerArgs(args), " ")
	assert.NotContains(t, redacted, passwordHash)
	assert.Contains(t, redacted, "--env ADMIN_PASSWORD_HASH=[REDACTED]")
	assert.Contains(t, redacted, "--env=ADMIN_PASSWORD_HASH=[REDACTED]")
	assert.Contains(t, redacted, "--rm")
}

func TestRunInDockerDoesNotLogPasswordHash(t *testing.T) {
	if runtime.GOOS == goosWindows {
		t.Skip("uses a shell script as a fake docker binary")
	}
	// Fake docker so no real daemon is touched; it accepts every subcommand.
	binDir := t.TempDir()
	script := filepath.Join(binDir, "docker")
	stub := []byte("#!/bin/sh\nexit 0\n")
	require.NoError(t, os.WriteFile(script, stub, 0o700)) //nolint:gosec // executable test stub
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	observed := log.InitTestObserved(t, zapcore.DebugLevel)
	cmd := &StartCmd{Password: canaryPassword}
	_, err := cmd.runInDocker(context.Background(), "devsy-test")
	require.NoError(t, err)

	passwordHash := hash.String(canaryPassword)
	require.NotZero(t, observed.Len())
	found := false
	for _, entry := range observed.All() {
		assert.NotContains(t, entry.Message, passwordHash)
		requirePasswordAbsent(t, entry.Message)
		if strings.Contains(entry.Message, "ADMIN_PASSWORD_HASH=[REDACTED]") {
			found = true
		}
	}
	assert.True(t, found, "expected the redacted docker command line to be logged")
}
