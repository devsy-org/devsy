package logout

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/devsy-org/devsy/pkg/platformclient/credstore"
)

// otherGateway is a second gateway. deletesAtCall records how many times the
// store had been cleared when each logout call arrived.
type otherGateway struct {
	server        *httptest.Server
	status        int
	header        http.Header
	calls         []string
	deletesAtCall []int
}

func (s *LogoutSuite) startOtherGateway(status int) *otherGateway {
	g := &otherGateway{status: status}
	g.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.calls = append(g.calls, r.Header.Get("Authorization"))
		g.deletesAtCall = append(g.deletesAtCall, s.store.deleteCall)
		maps.Copy(w.Header(), g.header)
		w.WriteHeader(g.status)
		if g.status >= http.StatusBadRequest {
			_, _ = w.Write(
				[]byte(`{"error":{"code":"` + otherProbe + `","message":"` + otherProbe + `"}}`),
			)
		}
	}))
	s.T().Cleanup(g.server.Close)
	return g
}

func (s *LogoutSuite) storeBoth(other *otherGateway) {
	s.store.stored.Logins = append(
		s.store.stored.Logins,
		s.credential(other.server.URL, otherProbe),
	)
}

func (s *LogoutSuite) TestEveryStoredLoginIsEndedBeforeAnyIsDeleted() {
	other := s.startOtherGateway(http.StatusNoContent)
	s.storeBoth(other)

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Equal([]string{"Bearer " + leakProbe}, s.calls)
	s.Equal([]string{"Bearer " + otherProbe}, other.calls)
	s.Equal([]int{0}, other.deletesAtCall)
	s.Equal(1, s.store.deleteCall)
	s.Contains(s.out.String(), s.server.URL+": Logged out.")
	s.Contains(s.out.String(), other.server.URL+": Logged out.")
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestUnauthorizedOnTheFirstLoginStillEndsTheSecond() {
	s.status = http.StatusUnauthorized
	other := s.startOtherGateway(http.StatusNoContent)
	s.storeBoth(other)

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Len(s.calls, 1)
	s.Equal([]string{"Bearer " + otherProbe}, other.calls)
	s.Equal(1, s.store.deleteCall)
	s.Contains(s.out.String(), s.server.URL+": Already logged out")
	s.Contains(s.out.String(), other.server.URL+": Logged out.")
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestNetworkErrorOnOneLoginStillEndsTheOthersAndKeepsTheStore() {
	other := s.startOtherGateway(http.StatusNoContent)
	s.server.Close()
	s.storeBoth(other)

	err := s.cmd.Run(context.Background())

	s.Require().Error(err)
	s.Contains(err.Error(), "could not end 1 of 2 sessions")
	s.Contains(err.Error(), s.server.URL)
	s.NotContains(err.Error(), other.server.URL)
	s.Equal([]string{"Bearer " + otherProbe}, other.calls)
	s.Zero(s.store.deleteCall)
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestRateLimitOnOneLoginShowsItsWaitAndStillEndsTheOthers() {
	other := s.startOtherGateway(http.StatusTooManyRequests)
	other.header = http.Header{retryAfterHeader: {"30"}}
	s.storeBoth(other)

	err := s.cmd.Run(context.Background())

	s.Require().ErrorContains(err, "retry after 30s")
	s.Len(s.calls, 1)
	s.Len(other.calls, 1)
	s.Zero(s.store.deleteCall)
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestEveryFailureIsReported() {
	s.status = http.StatusInternalServerError
	other := s.startOtherGateway(http.StatusInternalServerError)
	s.storeBoth(other)

	err := s.cmd.Run(context.Background())

	s.Require().ErrorContains(err, "could not end 2 of 2 sessions")
	s.Contains(err.Error(), s.server.URL)
	s.Contains(err.Error(), other.server.URL)
	s.Zero(s.store.deleteCall)
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestGatewayLabelsNeverCarryStoredURLSecrets() {
	other := s.startOtherGateway(http.StatusInternalServerError)
	s.storeBoth(other)
	s.status = http.StatusInternalServerError
	s.login().GatewayURL = credstore.NewGatewayURL(
		s.server.URL + "/?token=" + urlProbe + "#" + urlProbe,
	)
	s.store.stored.Logins[1].GatewayURL = credstore.NewGatewayURL(
		"https://user:" + urlProbe + "@" + "bad host/",
	)

	err := s.cmd.Run(context.Background())

	s.Require().Error(err)
	s.Contains(err.Error(), "could not end 1 of 2 sessions")
	s.Contains(err.Error(), s.server.URL+":")
	s.NotContains(err.Error(), "?token")
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestSuccessOutputNeverCarriesStoredURLSecrets() {
	other := s.startOtherGateway(http.StatusNoContent)
	s.storeBoth(other)
	s.login().GatewayURL = credstore.NewGatewayURL(s.server.URL + "/?token=" + urlProbe)
	s.store.stored.Logins[1].GatewayURL = credstore.NewGatewayURL(
		"https://user:" + urlProbe + "@example.test/",
	)

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Contains(s.out.String(), s.server.URL+": Logged out.")
	s.Contains(
		s.out.String(),
		"https://example.test: Removed the stored login.",
	)
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestUserinfoInAStoredURLIsNeverPrinted() {
	const nameCanary, wordCanary = "canary-user-1f", "canary-pass-2e"
	other := s.startOtherGateway(http.StatusNoContent)
	s.storeBoth(other)
	host := strings.TrimPrefix(s.server.URL, "http://")
	s.login().GatewayURL = credstore.NewGatewayURL(
		"http://" + nameCanary + ":" + wordCanary + "@" + host + "/v1?x=1",
	)

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Contains(s.out.String(), s.server.URL+": Removed the stored login.")
	s.Contains(s.out.String(), other.server.URL+": Logged out.")
	all := s.out.String() + s.errOut.String()
	for _, canary := range []string{nameCanary, wordCanary, "user", "pass"} {
		s.NotContains(all, canary)
	}
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestAnotherRunEndsOnlyWhatIsStillLive() {
	s.status = http.StatusUnauthorized
	other := s.startOtherGateway(http.StatusInternalServerError)
	s.storeBoth(other)
	s.Require().Error(s.cmd.Run(context.Background()))
	other.status = http.StatusNoContent

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Equal(1, s.store.deleteCall)
}

func (s *LogoutSuite) TestAReadableLoginIsEndedBesideAnUnreadableOne() {
	s.store.stored.Unreadable = true

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Equal([]string{"Bearer " + leakProbe}, s.calls)
	s.Equal(1, s.store.deleteCall)
	s.Contains(s.errOut.String(), "unreadable")
	s.Contains(s.out.String(), "Logged out.")
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestAReadableLoginIsEndedWhenTheKeychainIsLocked() {
	s.store.stored.KeychainUnreadable = true

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Equal([]string{"Bearer " + leakProbe}, s.calls)
	s.Contains(s.errOut.String(), "could not read the OS keychain")
	s.Equal(1, s.store.deleteCall)
}

func (s *LogoutSuite) TestAnExpiredLoginDoesNotStopALiveOne() {
	other := s.startOtherGateway(http.StatusNoContent)
	s.storeBoth(other)
	s.login().ExpiresAt = s.nowTime.Add(-time.Minute)

	s.Require().NoError(s.cmd.Run(context.Background()))

	s.Empty(s.calls)
	s.Equal([]string{"Bearer " + otherProbe}, other.calls)
	s.Equal(1, s.store.deleteCall)
}
