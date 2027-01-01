package workspaceaddress

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"os"
)

func (s *RouterSuite) serveSniffing() string {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	s.Require().NoError(err)
	server := &http.Server{Handler: s.router, ReadHeaderTimeout: readHeaderTimeout}
	sniffing := newSniffListener(listener, s.router.tlsConfig())
	go func() { _ = server.Serve(sniffing) }()
	s.T().Cleanup(func() { _ = server.Close() })
	return listener.Addr().String()
}

func (s *RouterSuite) client(address string, roots *x509.CertPool) *http.Client {
	transport := &http.Transport{
		DialContext: (&redirectDialer{address: address}).DialContext,
		TLSClientConfig: &tls.Config{
			RootCAs: roots, MinVersion: tls.VersionTLS12,
		},
		DisableKeepAlives: true,
	}
	return &http.Client{Transport: transport}
}

func (s *RouterSuite) fetch(
	client *http.Client,
	url string,
) (status int, body string, err error) {
	response, err := client.Get(url)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = response.Body.Close() }()
	read, err := io.ReadAll(response.Body)
	return response.StatusCode, string(read), err
}

func (s *RouterSuite) TestServesHTTPAndHTTPSOnTheSamePort() {
	authority, err := s.router.registry.Authority().Ensure()
	s.Require().NoError(err)
	data, err := os.ReadFile(authority.Path())
	s.Require().NoError(err)
	roots := x509.NewCertPool()
	s.Require().True(roots.AppendCertsFromPEM(data))
	s.handle = func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Header.Get("X-Forwarded-Proto")) // #nosec G705 -- test
	}
	client := s.client(s.serveSniffing(), roots)

	for _, host := range []string{testHost, "3000.api.localhost:15080"} {
		for _, scheme := range []string{schemeHTTP, schemeHTTPS} {
			status, body, err := s.fetch(client, scheme+"://"+host)
			s.Require().NoError(err, scheme+"://"+host)
			s.Equal(http.StatusOK, status)
			s.Equal(scheme, body)
		}
	}
	_, _, err = s.fetch(client, "https://other.localhost:15080")
	s.Error(err)
}

func (s *RouterSuite) TestHTTPSWithoutAnAuthorityFailsAndHTTPStillWorks() {
	client := s.client(s.serveSniffing(), x509.NewCertPool())
	_, _, err := s.fetch(client, "https://"+testHost)
	s.Require().Error(err)
	status, _, err := s.fetch(client, "http://"+testHost)
	s.Require().NoError(err)
	s.Equal(http.StatusOK, status)
}

func (s *RouterSuite) TestAddressesUseHTTPSOnlyOnceTrusted() {
	registry := s.router.registry
	s.Equal(schemeHTTP, registry.scheme())
	_, err := registry.Authority().Ensure()
	s.Require().NoError(err)
	s.Equal(schemeHTTP, registry.scheme())
	s.Require().NoError(registry.Authority().MarkTrusted())
	s.Equal(schemeHTTPS, registry.scheme())
	s.Require().NoError(registry.Authority().Remove())
	s.Equal(schemeHTTP, registry.scheme())
}

type redirectDialer struct{ address string }

func (d *redirectDialer) DialContext(ctx context.Context, network, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, network, d.address)
}
