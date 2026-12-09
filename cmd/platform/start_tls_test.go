package platform

import (
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	platformflags "github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// untrustedPlatform serves a self-signed certificate and counts the requests
// that complete a TLS handshake and reach its handler.
func untrustedPlatform(t *testing.T) (url string, hits *atomic.Int32) {
	t.Helper()
	hits = &atomic.Int32{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("not json"))
	}))
	t.Cleanup(server.Close)
	return server.URL, hits
}

func TestLoginViaCLIRejectsUntrustedCertificateByDefault(t *testing.T) {
	url, hits := untrustedPlatform(t)
	cmd := &StartCmd{Password: "secret"}

	err := cmd.loginViaCLI(url)

	var certErr *tls.CertificateVerificationError
	require.True(t, errors.As(err, &certErr), "got %v", err)
	assert.Zero(t, hits.Load(), "password was sent to a server with an untrusted certificate")
}

func TestLoginViaCLIAcceptsUntrustedCertificateWithOptIn(t *testing.T) {
	tests := map[string]struct {
		cmd *StartCmd
		env string
	}{
		"flag":                {cmd: &StartCmd{Insecure: true}},
		"env":                 {cmd: &StartCmd{}, env: "true"},
		"flag with env false": {cmd: &StartCmd{Insecure: true}, env: "false"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv(config.EnvInsecureTLS, tt.env)
			url, hits := untrustedPlatform(t)

			err := tt.cmd.loginViaCLI(url)

			// the handler answers with invalid JSON: the error is the decode
			// step, so the TLS handshake was accepted
			var certErr *tls.CertificateVerificationError
			require.Error(t, err)
			assert.False(t, errors.As(err, &certErr), "got %v", err)
			assert.EqualValues(t, 1, hits.Load())
		})
	}
}

func TestLoginSkipsAutomaticLoginForUntrustedCertificate(t *testing.T) {
	url, hits := untrustedPlatform(t)
	cmd := &StartCmd{
		Password:    "secret",
		GlobalFlags: platformflags.GlobalFlags{Config: filepath.Join(t.TempDir(), "platform.json")},
	}

	require.NoError(t, cmd.login(url))
	assert.Zero(t, hits.Load())
}
