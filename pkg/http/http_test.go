package http

import (
	"crypto/tls"
	"errors"
	nethttp "net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/config"
)

func TestInsecureTLSEnabled(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "unset defaults to secure", value: "", want: false},
		{name: "true enables insecure", value: "true", want: true},
		{name: "1 enables insecure", value: "1", want: true},
		{name: "false stays secure", value: "false", want: false},
		{name: "garbage stays secure", value: "yes-please", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(config.EnvInsecureTLS, tt.value)
			if got := InsecureTLSEnabled(); got != tt.want {
				t.Errorf("InsecureTLSEnabled() with %q = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

type idleClosingTransport struct {
	closed bool
}

func (t *idleClosingTransport) RoundTrip(req *nethttp.Request) (*nethttp.Response, error) {
	return nil, nil
}

func (t *idleClosingTransport) CloseIdleConnections() {
	t.closed = true
}

func TestCloseIdleConnections(t *testing.T) {
	mock := &idleClosingTransport{}
	rt := NewStallTransport(mock, time.Second)
	rt = WithUserAgent(rt, "test")
	rt = NewRetryTransport(rt, DefaultRetry)
	client := &nethttp.Client{Transport: rt}
	client.CloseIdleConnections()
	if !mock.closed {
		t.Fatalf("expected CloseIdleConnections forwarded to base transport")
	}
	CloseIdleConnections()
}

func TestTLSConfigVerifiesCertificatesUnlessOptedOut(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewTLSServer(
		nethttp.HandlerFunc(func(w nethttp.ResponseWriter, _ *nethttp.Request) {
			hits.Add(1)
		}),
	)
	defer server.Close()
	get := func(insecure bool) error {
		c := &nethttp.Client{Transport: &nethttp.Transport{TLSClientConfig: TLSConfig(insecure)}}
		defer c.CloseIdleConnections()
		resp, err := c.Get(server.URL)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}

	err := get(false)
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); !ok {
		t.Fatalf("untrusted certificate: got %v, want a certificate verification error", err)
	}
	if hits.Load() != 0 {
		t.Fatal("request reached the server although its certificate is untrusted")
	}
	if err := get(true); err != nil {
		t.Fatalf("explicit opt-in must accept the certificate: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("opt-in request hit the server %d times, want 1", hits.Load())
	}
}
