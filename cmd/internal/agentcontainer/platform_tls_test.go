//go:build !windows

package agentcontainer

import (
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/devsy-org/api/pkg/devsy"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// untrustedPlatformServer serves a self-signed certificate and counts the
// requests that reach its handler.
func untrustedPlatformServer(t *testing.T) (host string, hits *atomic.Int32) {
	t.Helper()
	hits = &atomic.Int32{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "https://"), hits
}

func TestStreamMountFromPlatformVerifiesCertificate(t *testing.T) {
	info := func(host string) *provider2.ContainerWorkspaceInfo {
		return &provider2.ContainerWorkspaceInfo{
			CLIOptions: provider2.CLIOptions{Platform: devsy.PlatformOptions{
				Enabled:           true,
				AccessKey:         "access-key",
				PlatformHost:      host,
				InstanceName:      "ws",
				InstanceNamespace: "ns",
			}},
		}
	}
	mount := &config.Mount{Source: "/src", Target: t.TempDir()}

	t.Run("rejects an untrusted certificate by default", func(t *testing.T) {
		t.Setenv(pkgconfig.EnvInsecureTLS, "")
		host, hits := untrustedPlatformServer(t)

		err := streamMountFromPlatform(t.Context(), info(host), mount)

		var certErr *tls.CertificateVerificationError
		require.True(t, errors.As(err, &certErr), "got %v", err)
		assert.Zero(t, hits.Load(), "access key was sent to an untrusted server")
	})

	t.Run("accepts it with DEVSY_INSECURE_TLS", func(t *testing.T) {
		t.Setenv(pkgconfig.EnvInsecureTLS, "true")
		host, hits := untrustedPlatformServer(t)

		err := streamMountFromPlatform(t.Context(), info(host), mount)

		require.ErrorContains(t, err, "status = 418")
		assert.EqualValues(t, 1, hits.Load())
	})
}

func TestPlatformClientVerifiesCertificate(t *testing.T) {
	platform := func(host string) devsy.PlatformOptions {
		return devsy.PlatformOptions{AccessKey: "access-key", PlatformHost: host}
	}

	t.Run("rejects an untrusted certificate by default", func(t *testing.T) {
		t.Setenv(pkgconfig.EnvInsecureTLS, "")
		host, hits := untrustedPlatformServer(t)

		err := newPlatformClient(platform(host)).RefreshSelf(t.Context())

		var certErr *tls.CertificateVerificationError
		require.True(t, errors.As(err, &certErr), "got %v", err)
		assert.Zero(t, hits.Load(), "access key was sent to an untrusted server")
	})

	t.Run("accepts it with DEVSY_INSECURE_TLS", func(t *testing.T) {
		t.Setenv(pkgconfig.EnvInsecureTLS, "true")
		host, hits := untrustedPlatformServer(t)

		_ = newPlatformClient(platform(host)).RefreshSelf(t.Context())

		assert.Positive(t, hits.Load())
	})
}
