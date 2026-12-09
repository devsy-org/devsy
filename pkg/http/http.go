package http

import (
	"crypto/tls"
	"net/http"
	"os"
	"strconv"
	"sync"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/version"
)

var (
	baseTransportMu   sync.Mutex
	baseTransportOnce sync.Once
	baseTransportInst *http.Transport

	httpClientOnce sync.Once
	httpClientInst *http.Client

	insecureClientOnce sync.Once
	insecureClientInst *http.Client
)

// baseRoundTripper is the shared transport that purpose-built clients wrap.
func baseRoundTripper() *http.Transport {
	baseTransportOnce.Do(func() {
		t := http.DefaultTransport.(*http.Transport).Clone()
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

// GetHTTPClient returns the shared client: base transport, stall guard,
// user-agent, and retry of idempotent requests. The stall guard bounds idle
// header/body waits, so it must not be used for intentionally-idle streams.
func GetHTTPClient() *http.Client {
	httpClientOnce.Do(func() {
		httpClientInst = wrapClient(baseRoundTripper())
	})
	return httpClientInst
}

// GetHTTPClientForTLS returns the shared client, or when insecure is true a
// client with the same wrappers that skips certificate verification. Callers
// must only pass insecure from an explicit opt-in such as a --insecure flag.
func GetHTTPClientForTLS(insecure bool) *http.Client {
	if !insecure {
		return GetHTTPClient()
	}
	insecureClientOnce.Do(func() {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.TLSClientConfig = TLSConfig(true)
		insecureClientInst = wrapClient(t)
	})
	return insecureClientInst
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

// TLSConfig returns the client TLS configuration for connections to Devsy
// Platform. Certificates are verified unless insecure is true, which callers
// must only derive from an explicit opt-in (a flag, a stored login setting or
// InsecureTLSEnabled).
func TLSConfig(insecure bool) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		// #nosec G402 -- verification is skipped only on explicit opt-in
		InsecureSkipVerify: insecure,
	}
}
