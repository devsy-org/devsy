package login

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/platformclient/credstore"
)

const oldSession = "sess_old-token-77aa"

var (
	errSave       = errors.New("keychain write failed")
	errUnreadable = errors.New("stored login is unreadable")
)

func (s *LoginSuite) storePrevious(gatewayURL string, expires time.Time) {
	s.store.previous = &credstore.Credential{
		GatewayURL: credstore.NewGatewayURL(
			gatewayURL,
		),
		Token:     credstore.NewSecret(oldSession),
		ExpiresAt: expires,
		UserID:    "u0",
	}
}

func (s *LoginSuite) laterThanNow() time.Time { return time.Now().Add(time.Hour) }

func (s *LoginSuite) TestReloginEndsThePreviousSessionAfterLoginAndBeforeSaving() {
	s.storePrevious(s.server.URL, s.laterThanNow())

	err := s.run()

	s.Require().NoError(err)
	s.Equal([]string{"login", "logout Bearer " + oldSession, "save"}, s.gateway.events)
	s.Equal([]string{"Bearer " + oldSession}, s.gateway.logoutTokens)
	s.Require().Len(s.store.saved, 1)
	s.Equal(probeSession, s.store.saved[0].Token.Reveal())
	s.NotContains(s.allOutput(), oldSession)
	s.NotContains(s.errOut.String(), "warning")
}

func (s *LoginSuite) TestReloginEndsThePreviousSessionAtItsOwnGateway() {
	other := &fakeGateway{}
	otherServer := httptest.NewServer(other)
	s.T().Cleanup(otherServer.Close)
	s.storePrevious(otherServer.URL, s.laterThanNow())

	s.Require().NoError(s.run())

	s.Equal([]string{"Bearer " + oldSession}, other.logoutTokens)
	s.Empty(s.gateway.logoutTokens)
	s.Equal(s.server.URL, s.store.saved[0].GatewayURL.Reveal())
}

func (s *LoginSuite) TestReloginIsSilentWhenTheGatewayForgotThePreviousSession() {
	s.storePrevious(s.server.URL, s.laterThanNow())
	s.gateway.logoutStatus = map[string]int{"Bearer " + oldSession: http.StatusUnauthorized}

	err := s.run()

	s.Require().NoError(err)
	s.Equal([]string{"Bearer " + oldSession}, s.gateway.logoutTokens)
	s.Require().Len(s.store.saved, 1)
	s.NotContains(s.errOut.String(), "warning")
}

func (s *LoginSuite) TestReloginIsSilentWhenTheForgetResponseIsHuge() {
	s.storePrevious(s.server.URL, s.laterThanNow())
	s.gateway.logoutStatus = map[string]int{"Bearer " + oldSession: http.StatusUnauthorized}
	s.gateway.logoutBody = strings.Repeat("x", 2<<20)

	err := s.run()

	s.Require().NoError(err)
	s.NotContains(s.errOut.String(), "warning")
	s.Require().Len(s.store.saved, 1)
}

func (s *LoginSuite) TestReloginWarnsOnceAndStillSavesWhenEndingThePreviousSessionFails() {
	s.storePrevious(s.server.URL, s.laterThanNow())
	s.gateway.logoutStatus = map[string]int{"Bearer " + oldSession: http.StatusInternalServerError}
	s.gateway.logoutBody = `{"error":{"code":"` + oldSession + `","message":"failed for ` + oldSession + `"}}`

	err := s.run()

	s.Require().NoError(err)
	s.Equal(1, strings.Count(s.errOut.String(), "warning:"))
	s.Contains(s.errOut.String(), "could not end the previous gateway session")
	s.Require().Len(s.store.saved, 1)
	s.Equal(probeSession, s.store.saved[0].Token.Reveal())
	s.NotContains(s.allOutput(), oldSession)
	s.requireNoSecrets(err)
}

func (s *LoginSuite) TestReloginWarnsWhenThePreviousGatewayURLIsUnusable() {
	s.storePrevious("not a url", s.laterThanNow())

	s.Require().NoError(s.run())

	s.Equal(1, strings.Count(s.errOut.String(), "warning:"))
	s.Empty(s.gateway.logoutTokens)
	s.Require().Len(s.store.saved, 1)
}

func (s *LoginSuite) TestFailedLoginLeavesThePreviousLoginAlone() {
	s.storePrevious(s.server.URL, s.laterThanNow())
	s.gateway.loginStatus = http.StatusUnauthorized

	err := s.run()

	s.Require().Error(err)
	s.Empty(s.gateway.logoutTokens)
	s.Empty(s.store.saved)
	s.Equal([]string{"login"}, s.gateway.events)
	s.requireNoSecrets(err)
}

func (s *LoginSuite) TestOrgFailureEndsOnlyTheNewSession() {
	s.storePrevious(s.server.URL, s.laterThanNow())
	s.cmd.Org = "missing"

	err := s.run()

	s.Require().Error(err)
	s.Equal([]string{"Bearer " + probeSession}, s.gateway.logoutTokens)
	s.Empty(s.store.saved)
}

func (s *LoginSuite) TestSaveFailureEndsTheNewSessionAfterThePreviousOne() {
	s.storePrevious(s.server.URL, s.laterThanNow())
	s.store.saveErr = errSave

	err := s.run()

	s.Require().ErrorIs(err, errSave)
	s.Equal([]string{"Bearer " + oldSession, "Bearer " + probeSession}, s.gateway.logoutTokens)
}

func (s *LoginSuite) TestReloginSkipsAnExpiredPreviousLogin() {
	s.storePrevious(s.server.URL, time.Now().Add(-time.Hour))

	s.Require().NoError(s.run())

	s.Empty(s.gateway.logoutTokens)
	s.Require().Len(s.store.saved, 1)
}

func (s *LoginSuite) TestReloginNeverEndsTheNewSessionWhenTheTokenIsReused() {
	s.store.previous = &credstore.Credential{
		GatewayURL: credstore.NewGatewayURL(
			s.server.URL,
		),
		Token:     credstore.NewSecret(probeSession),
		ExpiresAt: s.laterThanNow(),
	}

	s.Require().NoError(s.run())

	s.Empty(s.gateway.logoutTokens)
	s.Require().Len(s.store.saved, 1)
}

func (s *LoginSuite) TestReloginIgnoresAnUnreadablePreviousLogin() {
	s.store.loadErr = errUnreadable

	err := s.run()

	s.Require().NoError(err)
	s.Empty(s.gateway.logoutTokens)
	s.NotContains(s.errOut.String(), "warning")
	s.Require().Len(s.store.saved, 1)
}
