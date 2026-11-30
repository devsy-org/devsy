// Package tlstest starts HTTPS servers whose certificate fails verification in
// a chosen way, for tests of how a client reports certificate problems.
package tlstest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Options describes the certificate a server presents.
type Options struct {
	// Subject is the common name of the certificate and its issuer.
	Subject string
	// DNSNames are the names the certificate is valid for.
	DNSNames []string
	// OmitLoopbackIP leaves 127.0.0.1 out of the certificate, so a client that
	// dials the server by that address sees a host name mismatch.
	OmitLoopbackIP bool
	NotBefore      time.Time
	NotAfter       time.Time
	// Trusted makes the returned client accept the certificate as a root, so the
	// only failure left is what Options set (expiry, validity start or names).
	Trusted bool
}

// NewServer starts an HTTPS server on 127.0.0.1 and returns it with a client
// that dials it. The server stops when the test ends.
func NewServer(
	t testing.TB,
	handler http.Handler,
	opts Options,
) (*httptest.Server, *http.Client) {
	t.Helper()
	cert, leaf := newCertificate(t, opts)
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)

	roots := x509.NewCertPool()
	if opts.Trusted {
		roots.AddCert(leaf)
	}
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}}
	t.Cleanup(client.CloseIdleConnections)
	return server, client
}

func newCertificate(t testing.TB, opts Options) (tls.Certificate, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: opts.Subject},
		DNSNames:              opts.DNSNames,
		NotBefore:             opts.NotBefore,
		NotAfter:              opts.NotAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	if !opts.OmitLoopbackIP {
		template.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, leaf
}
