package logout

import (
	"time"

	"github.com/devsy-org/devsy/internal/platformclient/credstore"
	"github.com/devsy-org/devsy/internal/platformclient/tlstest"
)

const (
	certSubject = "canary-subject-7f3a"
	pathCanary  = "canary-path-5b21"
)

func (s *LogoutSuite) TestCertificateProblemsShowOneFixedTextAndKeepTheLogin() {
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
			server, client := tlstest.NewServer(s.T(), s.server.Config.Handler, opts)
			s.store.stored.Logins[0].GatewayURL = credstore.NewGatewayURL(server.URL)
			s.store.deleteCall = 0
			s.cmd.HTTPClient = client

			err := s.cmd.Run(s.T().Context())

			s.Require().Error(err)
			s.Contains(err.Error(), "gateway certificate is not trusted\n"+
				"Check the gateway URL and the system trust store.")
			s.Zero(s.store.deleteCall)
			text := err.Error() + s.out.String() + s.errOut.String()
			s.NotContains(text, certSubject)
			s.NotContains(text, "canary-host")
			s.NotContains(text, "x509")
			s.NotContains(text, "tls:")
		})
	}
}

func (s *LogoutSuite) TestCertificateProblemWithSeveralLoginsNamesNoCertificateDetails() {
	now := time.Now()
	server, client := tlstest.NewServer(s.T(), s.server.Config.Handler, tlstest.Options{
		Subject: certSubject, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
	})
	s.store.stored.Logins = []credstore.Credential{
		s.credential(server.URL+"/"+pathCanary, leakProbe), s.credential(s.server.URL, otherProbe),
	}
	s.cmd.HTTPClient = client

	err := s.cmd.Run(s.T().Context())

	s.Require().Error(err)
	s.Contains(err.Error(), "could not end 1 of 2 sessions; the stored logins were kept")
	s.Contains(err.Error(), server.URL+": gateway certificate is not trusted\n"+
		"Check the gateway URL and the system trust store.")
	s.Equal([]string{"Bearer " + otherProbe}, s.calls)
	s.Zero(s.store.deleteCall)
	text := err.Error() + s.out.String() + s.errOut.String()
	s.NotContains(text, pathCanary)
	s.NotContains(text, certSubject)
	s.NotContains(text, "x509")
	s.NotContains(text, "tls:")
}
