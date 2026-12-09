package platform

import (
	"io"
	"net/url"
	"os"
	"strings"
	"testing"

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
