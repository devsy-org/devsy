package platform

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/platform"
)

func (s *loginSuite) TestLoginVerifiesCertificateUnlessOptedOut() {
	s.T().Setenv(config.EnvInsecureTLS, "")
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	s.T().Cleanup(server.Close)
	devsyConfig := &config.Config{DefaultContext: "tls-test"}
	request := func(insecure bool) loginRequest {
		return loginRequest{
			URL:          server.URL,
			ProviderName: testPlatformProviderName,
			AccessKey:    "access-key",
			Insecure:     insecure,
		}
	}

	err := login(context.Background(), devsyConfig, request(false))

	s.Require().ErrorContains(err, "unsafe login endpoint")
	s.Zero(hits.Load(), "access key was sent to an untrusted server")

	err = login(context.Background(), devsyConfig, request(true))

	s.Require().Error(err)
	s.NotContains(err.Error(), "unsafe login endpoint")
	s.Positive(hits.Load())
}

// Older versions saved insecure=true on every login. Reusing the stored key
// must not carry that over as an opt-in.
func (s *loginSuite) TestLoginIgnoresLegacyStoredInsecureFlag() {
	s.T().Setenv(config.EnvInsecureTLS, "")
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	s.T().Cleanup(server.Close)
	devsyConfig := &config.Config{DefaultContext: config.DefaultContext}
	configPath, err := platform.DevsyConfigPath(
		devsyConfig.DefaultContext,
		testPlatformProviderName,
	)
	s.Require().NoError(err)
	legacy := `{"host":"` + server.URL + `","accesskey":"stored-key","insecure":true}`
	s.Require().NoError(os.MkdirAll(filepath.Dir(configPath), 0o750))
	s.Require().NoError(os.WriteFile(configPath, []byte(legacy), 0o600))

	err = login(context.Background(), devsyConfig, loginRequest{
		URL:          server.URL,
		ProviderName: testPlatformProviderName,
	})

	s.Require().ErrorContains(err, "unsafe login endpoint")
	s.Zero(hits.Load(), "stored access key was sent to an untrusted server")
}

func (s *loginSuite) TestFirstLoginVersionProbeHonorsInsecureFlag() {
	s.T().Setenv(config.EnvInsecureTLS, "")
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"devsyVersion":"0.5.0"}`))
	}))
	s.T().Cleanup(server.Close)
	newCmd := func(insecure bool) *LoginCmd {
		return &LoginCmd{
			Provider: testPlatformProviderName,
			Insecure: insecure,
		}
	}

	untrusted := newCmd(false)
	err := untrusted.resolveProviderSource(server.URL)

	s.Require().ErrorContains(err, "certificate")
	s.Zero(hits.Load())

	trusted := newCmd(true)
	err = trusted.resolveProviderSource(server.URL)

	s.Require().NoError(err)
	s.Equal(config.RepoSlug+"@v0.5.0", trusted.ProviderSource)
}

// A successful --insecure login stores the opt-in marker next to insecure=true.
// Without the marker a later command cannot tell it from the legacy value
// older versions wrote on every login.
func (s *loginSuite) TestInsecureLoginStoresOptInMarker() {
	s.T().Setenv(config.EnvInsecureTLS, "")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"kind":"Self","apiVersion":"management.devsy.sh/v1"}`))
	}))
	s.T().Cleanup(server.Close)
	devsyConfig := &config.Config{DefaultContext: config.DefaultContext}
	configPath, err := platform.DevsyConfigPath(
		devsyConfig.DefaultContext,
		testPlatformProviderName,
	)
	s.Require().NoError(err)

	err = login(context.Background(), devsyConfig, loginRequest{
		URL:          server.URL,
		ProviderName: testPlatformProviderName,
		AccessKey:    "access-key",
		Insecure:     true,
	})

	s.Require().NoError(err)
	stored, err := os.ReadFile(configPath) //nolint:gosec // G304 -- test file
	s.Require().NoError(err)
	fields := map[string]any{}
	s.Require().NoError(json.Unmarshal(stored, &fields))
	s.Equal(true, fields["insecure"])
	s.Equal(true, fields["tlsInsecureOptIn"])
}

// Reusing a saved key must also reuse the user's explicit opt-in, or a login
// against a self-signed host they already accepted is rejected.
func (s *loginSuite) TestLoginReusesStoredInsecureOptIn() {
	s.T().Setenv(config.EnvInsecureTLS, "")
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	s.T().Cleanup(server.Close)
	devsyConfig := &config.Config{DefaultContext: config.DefaultContext}
	configPath, err := platform.DevsyConfigPath(
		devsyConfig.DefaultContext,
		testPlatformProviderName,
	)
	s.Require().NoError(err)
	saved := `{"host":"` + server.URL +
		`","accesskey":"stored-key","insecure":true,"tlsInsecureOptIn":true}`
	s.Require().NoError(os.MkdirAll(filepath.Dir(configPath), 0o750))
	s.Require().NoError(os.WriteFile(configPath, []byte(saved), 0o600))

	err = login(context.Background(), devsyConfig, loginRequest{
		URL:          server.URL,
		ProviderName: testPlatformProviderName,
	})

	s.Require().Error(err)
	s.NotContains(err.Error(), "unsafe login endpoint")
	s.Positive(hits.Load())
}
