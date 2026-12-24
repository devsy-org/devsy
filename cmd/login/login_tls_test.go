package login

import (
	"fmt"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/platformclient/credstore"
	"github.com/devsy-org/devsy/internal/platformclient/tlstest"
)

const (
	certSubject    = "canary-subject-7f3a"
	keychainCanary = "canary-keychain-error /canary/path"
	keychainNotice = "warning: could not read the OS keychain; a login may still be stored there\n"
)

func (s *LoginSuite) TestCertificateProblemsShowOneFixedTextAndSaveNothing() {
	now := time.Now()
	cases := map[string]tlstest.Options{
		"unknown authority": {
			Subject: certSubject, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		},
		"wrong host": {
			Subject: certSubject, DNSNames: []string{"canary-host.example"}, OmitLoopbackIP: true,
			NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), Trusted: true,
		},
		"expired": {
			Subject: certSubject, NotBefore: now.Add(-48 * time.Hour),
			NotAfter: now.Add(-24 * time.Hour), Trusted: true,
		},
		"not yet valid": {
			Subject: certSubject, NotBefore: now.Add(24 * time.Hour),
			NotAfter: now.Add(48 * time.Hour), Trusted: true,
		},
	}
	for name, opts := range cases {
		s.Run(name, func() {
			server, client := tlstest.NewServer(s.T(), s.gateway, opts)
			s.errOut.Reset()
			s.cmd.In = strings.NewReader(userEmail + "\n" + probeSecret + "\n")
			s.cmd.HTTPClient = client

			err := s.cmd.Run(s.T().Context(), server.URL)

			s.Require().Error(err)
			s.Equal("logging in: gateway certificate is not trusted\n"+
				"Check the gateway URL and the system trust store.", err.Error())
			s.Empty(s.store.saved)
			s.requireNoCertificateDetails(err)
		})
	}
}

func (s *LoginSuite) TestPlainNetworkErrorKeepsItsMessage() {
	server, client := tlstest.NewServer(s.T(), s.gateway, tlstest.Options{
		Subject: certSubject, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), Trusted: true,
	})
	server.Close()
	s.cmd.HTTPClient = client

	err := s.cmd.Run(s.T().Context(), server.URL)

	s.Require().EqualError(err, "logging in: calling gateway: could not reach the gateway")
}

func (s *LoginSuite) TestUnreadableKeychainWarnsOnceAndLoginContinues() {
	s.cmd.In = strings.NewReader(userEmail + "\n")
	s.cmd.readSecret = func() (string, error) { return probeSecret, nil }
	s.store.loadErr = fmt.Errorf("%w: %s", credstore.ErrKeychainUnreadable, keychainCanary)

	err := s.run()

	s.Require().NoError(err)
	s.Len(s.store.saved, 1)
	s.Equal(1, strings.Count(s.errOut.String(), keychainNotice))
	s.Contains(s.errOut.String(), "\n"+keychainNotice)
	s.NotContains(s.allOutput(), keychainCanary)
	s.NotContains(s.allOutput(), "/canary/path")
	s.Contains(s.out.String(), "Logged in as")
}

func (s *LoginSuite) TestNoStoredLoginWarnsNothingAboutTheKeychain() {
	s.Require().NoError(s.run())

	s.NotContains(s.errOut.String(), "keychain")
}

func (s *LoginSuite) TestOtherLoadFailuresDoNotMentionTheKeychain() {
	s.store.loadErr = fmt.Errorf("decoding: %s", keychainCanary)

	s.Require().NoError(s.run())

	s.NotContains(s.allOutput(), "keychain")
	s.NotContains(s.allOutput(), keychainCanary)
}

func (s *LoginSuite) requireNoCertificateDetails(err error) {
	text := s.allOutput() + err.Error()
	s.NotContains(text, certSubject)
	s.NotContains(text, "canary-host")
	s.NotContains(text, "x509")
	s.NotContains(text, "tls:")
}
