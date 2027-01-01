package localca

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"
)

const domain = "api.localhost"

type AuthoritySuite struct {
	suite.Suite
	store     Store
	authority Authority
}

func TestAuthoritySuite(t *testing.T) { suite.Run(t, new(AuthoritySuite)) }

func (s *AuthoritySuite) SetupTest() {
	s.store = Store{Dir: filepath.Join(s.T().TempDir(), "authority")}
	authority, err := s.store.Ensure()
	s.Require().NoError(err)
	s.authority = authority
}

func (s *AuthoritySuite) TestIssuesForAWorkspaceAndItsPorts() {
	cert, err := s.authority.Issue(domain)
	s.Require().NoError(err)
	for _, name := range []string{domain, "3000.api.localhost"} {
		s.Require().NoError(s.verify(cert, name), name)
	}
	s.Error(s.verify(cert, "other.localhost"))
}

func (s *AuthoritySuite) TestCannotVouchForOtherNames() {
	for _, name := range []string{"example.com", "localhost.example.com", "evillocalhost"} {
		cert, err := s.authority.Issue(name)
		s.Require().NoError(err)
		var invalid x509.CertificateInvalidError
		s.ErrorAs(s.verify(cert, name), &invalid, name)
	}
}

func (s *AuthoritySuite) TestKeepsTheAuthorityAndProtectsItsKey() {
	again, err := s.store.Ensure()
	s.Require().NoError(err)
	s.Equal(s.authority.Thumbprint(), again.Thumbprint())
	info, err := os.Stat(filepath.Join(s.store.Dir, keyFile))
	s.Require().NoError(err)
	s.Equal(os.FileMode(0o600), info.Mode().Perm())
}

func (s *AuthoritySuite) TestTheIssuerReusesCertificatesUntilTheAuthorityChanges() {
	issuer := &Issuer{Store: s.store}
	first, err := issuer.Certificate(domain)
	s.Require().NoError(err)
	second, err := issuer.Certificate(domain)
	s.Require().NoError(err)
	s.Same(first, second)
	s.Require().NoError(s.store.Remove())
	_, err = issuer.Certificate(domain)
	s.Require().ErrorIs(err, ErrNone)
	_, err = s.store.Ensure()
	s.Require().NoError(err)
	third, err := issuer.Certificate(domain)
	s.Require().NoError(err)
	s.NotSame(first, third)
}

func (s *AuthoritySuite) TestAFailedStoreQueryIsAnError() {
	r := &recorder{reply: func(string) ([]byte, error) { return nil, os.ErrPermission }}
	err := s.system(osWindows, r).Uninstall(context.Background(), s.authority)
	s.Require().ErrorIs(err, os.ErrPermission)
	system := s.system("linux", r)
	database := filepath.Join(system.Home, ".pki", "nssdb")
	s.Require().NoError(os.MkdirAll(database, 0o700))
	s.Require().NoError(os.WriteFile(filepath.Join(database, "cert9.db"), nil, 0o600))
	err = system.Uninstall(context.Background(), s.authority)
	s.Require().ErrorIs(err, os.ErrPermission)
}

type recorder struct {
	calls []string
	reply func(call string) ([]byte, error)
}

func (r *recorder) run(_ context.Context, name string, args ...string) ([]byte, error) {
	call := name + " " + strings.Join(args, " ")
	r.calls = append(r.calls, call)
	if r.reply != nil {
		return r.reply(call)
	}
	return nil, nil
}

func (s *AuthoritySuite) TestWindowsUsesTheUserStore() {
	thumbprint := s.authority.Thumbprint()
	r := &recorder{reply: func(string) ([]byte, error) {
		return []byte("Cert Hash(sha1): " + thumbprint), nil
	}}
	system := s.system(osWindows, r)
	_, err := system.Install(context.Background(), s.authority)
	s.Require().NoError(err)
	s.Require().NoError(system.Uninstall(context.Background(), s.authority))
	s.Equal([]string{
		"certutil -user -addstore Root " + s.authority.Path(),
		"certutil -user -store Root",
		"certutil -user -delstore Root " + thumbprint,
	}, r.calls)
}

func (s *AuthoritySuite) TestMacOSUsesTheLoginKeychain() {
	thumbprint := strings.ToUpper(s.authority.Thumbprint())
	r := &recorder{reply: func(call string) ([]byte, error) {
		switch {
		case call == "security login-keychain":
			return []byte("    \"/Users/me/Library/Keychains/login.keychain-db\"\n"), nil
		case strings.HasPrefix(call, "security find-certificate"):
			return []byte("SHA-1 hash: " + thumbprint), nil
		}
		return nil, nil
	}}
	system := s.system(osDarwin, r)
	_, err := system.Install(context.Background(), s.authority)
	s.Require().NoError(err)
	s.Require().NoError(system.Uninstall(context.Background(), s.authority))
	s.Contains(r.calls, "security add-trusted-cert -r trustRoot -p ssl -p basic "+
		"-k /Users/me/Library/Keychains/login.keychain-db "+s.authority.Path())
	s.Contains(r.calls, "security delete-certificate -Z "+thumbprint+
		" /Users/me/Library/Keychains/login.keychain-db")
}

func (s *AuthoritySuite) TestLinuxWithoutCertutilSaysWhatToInstall() {
	r := &recorder{reply: func(string) ([]byte, error) { return nil, exec.ErrNotFound }}
	_, err := s.system("linux", r).Install(context.Background(), s.authority)
	s.ErrorIs(err, ErrNoCertutil)
}

func (s *AuthoritySuite) TestLinuxTrustsAndForgetsInRealDatabases() {
	if _, err := exec.LookPath("certutil"); err != nil {
		s.T().Skip("certutil is not installed")
	}
	home := s.T().TempDir()
	system := System{OS: "linux", Home: home, DataHome: filepath.Join(home, "data"), Run: run}
	ctx := context.Background()
	firefox := filepath.Join(home, ".mozilla", "firefox", "p.default")
	s.Require().NoError(os.MkdirAll(firefox, 0o700))
	s.Require().NoError(system.certutil(ctx, firefox, "-N", "--empty-password"))

	stores, err := system.Install(ctx, s.authority)
	s.Require().NoError(err)
	chrome := filepath.Join(home, ".pki", "nssdb")
	s.ElementsMatch([]string{firefox, chrome}, stores)
	for _, database := range stores {
		s.Require().NoError(system.certutil(ctx, database, "-L", "-n", s.authority.Name()))
	}
	s.Require().NoError(system.Uninstall(ctx, s.authority))
	for _, database := range stores {
		err := system.certutil(ctx, database, "-L", "-n", s.authority.Name())
		s.Require().Error(err)
		s.Require().NotErrorIs(err, ErrNoCertutil)
	}
}

func (s *AuthoritySuite) verify(cert *tls.Certificate, name string) error {
	roots := x509.NewCertPool()
	roots.AddCert(s.authority.cert)
	_, err := cert.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: name})
	return err
}

func (s *AuthoritySuite) system(goos string, r *recorder) System {
	home := s.T().TempDir()
	return System{OS: goos, Home: home, DataHome: filepath.Join(home, "data"), Run: r.run}
}
