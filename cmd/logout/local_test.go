package logout

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/platformclient/credstore"
)

// failingTransport fails the test when anything tries to reach a gateway.
type failingTransport struct{ s *LogoutSuite }

func (f failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	f.s.Fail("the gateway was contacted")
	return nil, errors.New("blocked")
}

func (s *LogoutSuite) localCmd() {
	s.cmd.Local = true
	s.cmd.HTTPClient = &http.Client{Transport: failingTransport{s: s}}
}

func (s *LogoutSuite) TestLocalRemovesTheLoginAndNeverContactsTheGateway() {
	s.localCmd()

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Empty(s.calls)
	s.Equal(1, s.store.deleteCall)
	s.Contains(s.out.String(), "Removed the stored login without contacting the gateway.")
	s.Contains(s.out.String(), "server session was not ended")
	s.Contains(s.out.String(), "24 hours")
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestLocalWorksWhenTheGatewayIsGone() {
	s.localCmd()
	s.server.Close()

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Equal(1, s.store.deleteCall)
	s.Contains(s.out.String(), "was not ended")
}

func (s *LogoutSuite) TestLocalRemovesAnExpiredLoginWithTheSameNote() {
	s.localCmd()
	s.login().ExpiresAt = s.nowTime.Add(-time.Hour)

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Empty(s.calls)
	s.Equal(1, s.store.deleteCall)
	s.Contains(s.out.String(), "was not ended")
}

func (s *LogoutSuite) TestLocalRemovesEveryStoredLogin() {
	other := s.startOtherGateway(http.StatusNoContent)
	s.storeBoth(other)
	s.localCmd()

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Empty(s.calls)
	s.Empty(other.calls)
	s.Equal(1, s.store.deleteCall)
	s.Contains(s.out.String(), "Removed the stored logins without contacting the gateway.")
	s.Contains(s.out.String(), "server sessions were not ended")
	s.Contains(s.out.String(), "(up to 24 hours)")
}

func (s *LogoutSuite) TestLocalWithNothingStoredSaysNotLoggedIn() {
	s.store.stored = credstore.Stored{}
	s.localCmd()

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Equal(1, s.store.deleteCall)
	s.Equal("Not logged in.\n", s.out.String())
}

func (s *LogoutSuite) TestLocalStillWarnsAboutAnUnreadableKeychain() {
	s.store.stored = credstore.Stored{KeychainUnreadable: true}
	s.localCmd()

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Equal(1, s.store.deleteCall)
	s.requireKeychainWarningOnce()
}

func (s *LogoutSuite) TestLocalReportsAnUnconfirmedKeychainRemovalAsAWarning() {
	s.store.deleteErr = credstore.ErrUnconfirmed
	s.localCmd()

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Contains(s.errOut.String(), "could not confirm removal from the OS keychain")
}

func (s *LogoutSuite) TestLocalFailsWhenTheLoginCannotBeRemoved() {
	s.store.deleteErr = errors.New("disk full")
	s.localCmd()

	err := s.cmd.Run(context.Background())

	s.Require().ErrorContains(err, "removing the stored login")
	s.Empty(s.calls)
	s.NotContains(s.out.String(), "Removed")
}

func (s *LogoutSuite) TestWithoutLocalTheGatewayIsStillCalled() {
	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Len(s.calls, 1)
	s.Contains(s.out.String(), "Logged out.")
}

func (s *LogoutSuite) TestCommandNamesTheLocalFlag() {
	cmd := NewLogoutCmd()

	flag := cmd.Flags().Lookup("local")
	s.Require().NotNil(flag)
	s.Equal("false", flag.DefValue)
	s.Contains(cmd.Long, "--local removes the stored credential without contacting the gateway.")
	s.Contains(cmd.Long, "24 hours")
	s.Contains(cmd.Example, "devsy logout --local")
}

func (s *LogoutSuite) TestLocalFlagOnTheCommandRemovesTheLoginWithoutAnyRequest() {
	s.cmd.HTTPClient = &http.Client{Transport: failingTransport{s: s}}
	command := newLogoutCmd(s.cmd)
	command.SetOut(s.out)
	command.SetErr(s.errOut)
	command.SetArgs([]string{"--local"})

	err := command.ExecuteContext(context.Background())

	s.Require().NoError(err)
	s.Empty(s.calls)
	s.Equal(1, s.store.deleteCall)
	s.Contains(s.out.String(), "was not ended")
}

// requireKeychainWarningOnce checks the exact line and that it prints once.
func (s *LogoutSuite) requireKeychainWarningOnce() {
	want := "warning: " + credstore.KeychainUnreadableWarning
	count := 0
	for line := range strings.SplitSeq(s.errOut.String(), "\n") {
		if line == want {
			count++
		}
	}
	s.Equal(1, count)
}

func (s *LogoutSuite) TestLocalWithAnUnreadableKeychainAndNoLoginDoesNotClaimNotLoggedIn() {
	s.store.stored = credstore.Stored{KeychainUnreadable: true}
	s.store.deleteErr = credstore.ErrUnconfirmed
	s.localCmd()

	s.Require().NoError(s.cmd.Run(context.Background()))

	s.Equal("No stored login found. The OS keychain could not be read.\n", s.out.String())
	s.requireKeychainWarningOnce()
	s.Contains(s.errOut.String(), "could not confirm removal from the OS keychain")
}

func (s *LogoutSuite) TestLocalRemovesAnUnreadableEntryAndSaysSo() {
	s.store.stored = credstore.Stored{Unreadable: true}
	s.localCmd()

	s.Require().NoError(s.cmd.Run(context.Background()))

	s.Equal(1, s.store.deleteCall)
	s.Contains(s.errOut.String(), "a stored login is unreadable")
	s.Contains(s.out.String(), "Removed the stored login without contacting the gateway.")
	s.NotContains(s.out.String(), "Not logged in.")
}

func (s *LogoutSuite) TestLocalOutputNeverShowsTheStoredURL() {
	const nameCanary, wordCanary = "canary-user-7c", "canary-pass-8d"
	s.login().GatewayURL = credstore.NewGatewayURL("https://" + nameCanary + ":" + wordCanary +
		"@gateway.example:8443/" + urlProbe + "?token=" + urlProbe + "#" + urlProbe)
	s.localCmd()

	s.Require().NoError(s.cmd.Run(context.Background()))

	for _, canary := range []string{nameCanary, wordCanary, urlProbe, leakProbe} {
		s.NotContains(s.out.String(), canary)
		s.NotContains(s.errOut.String(), canary)
	}
}

func (s *LogoutSuite) TestLocalWithALoginAndAnUnreadableKeychainReportsTheRemoval() {
	s.store.stored.KeychainUnreadable = true
	s.localCmd()

	s.Require().NoError(s.cmd.Run(context.Background()))

	s.Equal(1, s.store.deleteCall)
	s.Contains(s.out.String(), "Removed the stored login without contacting the gateway.")
	s.NotContains(s.out.String(), "No stored login found")
	s.requireKeychainWarningOnce()
}
