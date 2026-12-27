package http

import (
	"crypto/tls"
	"net/http"
	"os"
	"strconv"
	"sync"

	"github.com/devsy-org/devsy/internal/version"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
)

var (
	baseTransportMu   sync.Mutex
	baseTransportOnce sync.Once
	baseTransportInst *http.Transport

	httpClientOnce sync.Once
	httpClientInst *http.Client
)

// baseRoundTripper is the shared transport that purpose-built clients wrap.
func baseRoundTripper() *http.Transport {
	baseTransportOnce.Do(func() {
		t := cloneDefaultTransport()
		if InsecureTLSEnabled() {
			// #nosec G402 -- enabled with DEVSY_INSECURE_TLS env
			t.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
			log.Warnf("TLS certificate verification is disabled (%s)", config.EnvInsecureTLS)
		}
		baseTransportMu.Lock()
		baseTransportInst = t
		baseTransportMu.Unlock()
	})
	baseTransportMu.Lock()
	defer baseTransportMu.Unlock()
	return baseTransportInst
}

func cloneDefaultTransport() *http.Transport {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		return t.Clone()
	}
	return &http.Transport{Proxy: http.ProxyFromEnvironment}
}

// GetHTTPClient returns the shared client: base transport, stall guard,
// user-agent, and retry of idempotent requests. The stall guard bounds idle
// header/body waits, so it must not be used for intentionally-idle streams.
func GetHTTPClient() *http.Client {
	httpClientOnce.Do(func() {
		httpClientInst = wrapClient(baseRoundTripper())
	})
	return httpClientInst
}

func wrapClient(base http.RoundTripper) *http.Client {
	rt := NewStallTransport(base, DefaultStallTimeout)
	rt = WithUserAgent(rt, UserAgent())
	rt = NewRetryTransport(rt, DefaultRetry)
	return &http.Client{Transport: rt}
}

func CloseIdleConnections() {
	baseTransportMu.Lock()
	tr := baseTransportInst
	baseTransportMu.Unlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
}

// UserAgent is the value sent on requests made through the package's clients.
func UserAgent() string {
	return config.BinaryName + "/" + version.GetVersion()
}

// InsecureTLSEnabled reports whether the user opted out of TLS certificate
// verification. Verification is on by default and is only disabled when
// EnvInsecureTLS is set to a truthy value.
func InsecureTLSEnabled() bool {
	enabled, _ := strconv.ParseBool(os.Getenv(config.EnvInsecureTLS))
	return enabled
}
