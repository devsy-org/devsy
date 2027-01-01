package localca

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1" // #nosec G505 -- certificate thumbprints, as the system stores name them
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
)

const (
	certFile    = "authority.pem"
	keyFile     = "authority-key.pem"
	trustedFile = "trusted"
	lockFile    = "lock"

	permittedDomain = "localhost"

	authorityLifetime = 10 * 365 * 24 * time.Hour
	serverLifetime    = 90 * 24 * time.Hour
	clockSkew         = time.Hour
	renewBefore       = 24 * time.Hour
)

var ErrNone = errors.New("no local certificate authority")

type Authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	path string
}

func (a Authority) Path() string { return a.path }

func (a Authority) Thumbprint() string {
	sum := sha1.Sum(a.cert.Raw) // #nosec G401 -- an identifier, not a signature
	return hex.EncodeToString(sum[:])
}

func (a Authority) Name() string {
	sum := sha256.Sum256(a.cert.Raw)
	return "Devsy local addresses " + hex.EncodeToString(sum[:4])
}

type Store struct {
	Dir string
}

func (s Store) Load() (Authority, error) {
	certPath := filepath.Join(s.Dir, certFile)
	pair, err := tls.LoadX509KeyPair(certPath, filepath.Join(s.Dir, keyFile))
	if errors.Is(err, fs.ErrNotExist) {
		return Authority{}, ErrNone
	}
	if err != nil {
		return Authority{}, fmt.Errorf("load the local certificate authority: %w", err)
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return Authority{}, fmt.Errorf("parse the local certificate authority: %w", err)
	}
	key, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if !ok {
		return Authority{}, errors.New("the local certificate authority has an unexpected key type")
	}
	return Authority{cert: cert, key: key, path: certPath}, nil
}

func (s Store) Ensure() (Authority, error) {
	authority, err := s.Load()
	if err == nil && time.Now().Before(authority.cert.NotAfter.Add(-serverLifetime)) {
		return authority, nil
	}
	if err != nil && !errors.Is(err, ErrNone) {
		return Authority{}, err
	}
	if err := s.create(); err != nil {
		return Authority{}, err
	}
	return s.Load()
}

func (s Store) Lock() (unlock func(), err error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("create %s: %w", s.Dir, err)
	}
	lock := flock.New(filepath.Join(s.Dir, lockFile))
	if err := lock.Lock(); err != nil {
		return nil, fmt.Errorf("lock the local certificate authority: %w", err)
	}
	return func() { _ = lock.Unlock() }, nil
}

func (s Store) Trusted() bool {
	_, err := os.Stat(filepath.Join(s.Dir, trustedFile))
	return err == nil
}

func (s Store) MarkTrusted() error {
	return os.WriteFile(filepath.Join(s.Dir, trustedFile), nil, 0o600)
}

func (s Store) ForgetTrust() error {
	err := os.Remove(filepath.Join(s.Dir, trustedFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s Store) Remove() error {
	for _, name := range []string{trustedFile, keyFile, certFile} {
		err := os.Remove(filepath.Join(s.Dir, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove the local certificate authority: %w", err)
		}
	}
	return nil
}

func (s Store) create() error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("generate a key: %w", err)
	}
	template, err := newTemplate(authorityLifetime)
	if err != nil {
		return err
	}
	host, err := os.Hostname()
	if err != nil {
		host = "this computer"
	}
	template.Subject = pkix.Name{
		CommonName:   "Devsy local addresses on " + host,
		Organization: []string{"Devsy"},
	}
	template.IsCA = true
	template.BasicConstraintsValid = true
	template.MaxPathLenZero = true
	template.KeyUsage = x509.KeyUsageCertSign
	template.PermittedDNSDomainsCritical = true
	template.PermittedDNSDomains = []string{permittedDomain}
	template.ExcludedIPRanges = []*net.IPNet{
		{IP: net.IPv4zero.To4(), Mask: net.CIDRMask(0, 32)},
		{IP: net.IPv6zero, Mask: net.CIDRMask(0, 128)},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return fmt.Errorf("create the local certificate authority: %w", err)
	}
	return s.write(der, key)
}

func (s Store) write(der []byte, key *ecdsa.PrivateKey) error {
	encoded, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return fmt.Errorf("encode the key: %w", err)
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", s.Dir, err)
	}
	if err := s.ForgetTrust(); err != nil {
		return err
	}
	files := []struct {
		name  string
		block *pem.Block
	}{
		{keyFile, &pem.Block{Type: "PRIVATE KEY", Bytes: encoded}},
		{certFile, &pem.Block{Type: "CERTIFICATE", Bytes: der}},
	}
	for _, file := range files {
		path := filepath.Join(s.Dir, file.name)
		if err := os.WriteFile(path, pem.EncodeToMemory(file.block), 0o600); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
	}
	return nil
}

func (a Authority) Issue(domain string) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate a key: %w", err)
	}
	template, err := newTemplate(serverLifetime)
	if err != nil {
		return nil, err
	}
	template.Subject = pkix.Name{Organization: []string{"Devsy"}}
	template.DNSNames = []string{domain, "*." + domain}
	template.KeyUsage = x509.KeyUsageDigitalSignature
	template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	der, err := x509.CreateCertificate(rand.Reader, template, a.cert, key.Public(), a.key)
	if err != nil {
		return nil, fmt.Errorf("create a certificate for %s: %w", domain, err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parse the certificate for %s: %w", domain, err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

func newTemplate(lifetime time.Duration) (*x509.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, fmt.Errorf("pick a serial number: %w", err)
	}
	now := time.Now()
	return &x509.Certificate{
		SerialNumber: serial,
		NotBefore:    now.Add(-clockSkew),
		NotAfter:     now.Add(lifetime),
	}, nil
}
