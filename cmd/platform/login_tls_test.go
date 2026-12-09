package platform

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"

	"github.com/devsy-org/devsy/pkg/config"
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
