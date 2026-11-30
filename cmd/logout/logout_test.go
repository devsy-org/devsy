package logout

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/platformclient/credstore"
	"github.com/stretchr/testify/suite"
)

const (
	retryAfterHeader = "Retry-After"
	leakProbe        = "sess_canary-token-55ab"
	otherProbe       = "sess_canary-token-91cd"
	urlProbe         = "url-secret-4e7b"
)

type fakeStore struct {
	stored     credstore.Stored
	deleteErr  error
	deleteCall int
}

func (f *fakeStore) LoadAll() credstore.Stored { return f.stored }

func (f *fakeStore) Delete() error {
	f.deleteCall++
	return f.deleteErr
}

type LogoutSuite struct {
	suite.Suite
	status  int
	body    string
	header  http.Header
	calls   []string
	paths   []string
	server  *httptest.Server
	store   *fakeStore
	out     *bytes.Buffer
	errOut  *bytes.Buffer
	cmd     *Cmd
	nowTime time.Time
}

func TestLogoutSuite(t *testing.T) {
	suite.Run(t, new(LogoutSuite))
}

func (s *LogoutSuite) SetupTest() {
	s.status, s.body, s.header, s.calls, s.paths = http.StatusNoContent, "", nil, nil, nil
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.calls = append(s.calls, r.Header.Get("Authorization"))
		s.paths = append(s.paths, r.Method+" "+r.URL.Path)
		maps.Copy(w.Header(), s.header)
		w.WriteHeader(s.status)
		if s.status >= 400 {
			body := s.body
			if body == "" {
				body = `{"error":{"code":"unauthorized","message":"invalid session"}}`
			}
			_, _ = w.Write([]byte(body))
		}
	}))
	s.T().Cleanup(s.server.Close)
	s.nowTime = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	s.store = &fakeStore{stored: credstore.Stored{Logins: []credstore.Credential{s.credential(
		s.server.URL, leakProbe,
	)}}}
	s.out, s.errOut = &bytes.Buffer{}, &bytes.Buffer{}
	s.cmd = &Cmd{
		Out: s.out, ErrOut: s.errOut, Store: s.store,
		Now: func() time.Time { return s.nowTime },
	}
}

func (s *LogoutSuite) TestLogoutEndsTheSessionAndDeletesTheLogin() {
	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Equal([]string{"Bearer " + leakProbe}, s.calls)
	s.Equal([]string{"POST /v1/auth/logout"}, s.paths)
	s.Equal(1, s.store.deleteCall)
	s.Contains(s.out.String(), "Logged out.")
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestUnauthorizedMeansAlreadyLoggedOut() {
	s.status = http.StatusUnauthorized

	err := s.cmd.Run(context.Background())

	s.Require().NoError(err)
	s.Equal(1, s.store.deleteCall)
	s.Contains(s.out.String(), "Already logged out")
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestRateLimitShowsRetryAfterAndKeepsTheLogin() {
	s.status = http.StatusTooManyRequests
	s.header = http.Header{retryAfterHeader: {"30"}}

	err := s.cmd.Run(context.Background())

	s.Require().ErrorContains(err, "retry after 30s")
	s.Zero(s.store.deleteCall)
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestGatewayTextThatEchoesTheTokenIsNeverShown() {
	s.body = `{"error":{"code":"` + leakProbe + `","message":"bad token ` + leakProbe + `"}}`
	for _, status := range []int{http.StatusInternalServerError, http.StatusTooManyRequests} {
		s.status = status
		s.header = http.Header{retryAfterHeader: {"7"}}

		err := s.cmd.Run(context.Background())

		s.Require().Error(err, status)
		s.requireNoSecrets(err)
	}
}

func (s *LogoutSuite) TestGatewayFailureKeepsTheLogin() {
	s.status = http.StatusInternalServerError

	err := s.cmd.Run(context.Background())

	s.Require().ErrorContains(err, "stored login was kept")
	s.Zero(s.store.deleteCall)
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestUnreachableGatewayKeepsTheLogin() {
	s.server.Close()

	err := s.cmd.Run(context.Background())

	s.Require().ErrorContains(err, "stored login was kept")
	s.Zero(s.store.deleteCall)
	s.requireNoSecrets(err)
}

func (s *LogoutSuite) TestExpiredLoginIsDeletedWithoutCallingTheGateway() {
	s.login().ExpiresAt = s.nowTime.Add(-time.Minute)

	s.Require().NoError(s.cmd.Run(context.Background()))

	s.Empty(s.calls)
	s.Equal(1, s.store.deleteCall)
	s.Contains(s.out.String(), "expired")
}

func (s *LogoutSuite) TestNotLoggedInStillDeletesAndSucceeds() {
	s.store.stored = credstore.Stored{}

	s.Require().NoError(s.cmd.Run(context.Background()))

	s.Empty(s.calls)
	s.Equal(1, s.store.deleteCall)
	s.Contains(s.out.String(), "Not logged in.")
	s.Empty(s.errOut.String())
}

func (s *LogoutSuite) TestUnreadableKeychainWarnsAndStillDeletes() {
	s.store.stored = credstore.Stored{KeychainUnreadable: true}
	s.store.deleteErr = credstore.ErrUnconfirmed

	s.Require().NoError(s.cmd.Run(context.Background()))

	s.Equal(1, s.store.deleteCall)
	s.Contains(s.errOut.String(), "could not read the OS keychain")
	s.Contains(s.errOut.String(), "could not confirm removal")
}

func (s *LogoutSuite) TestUnconfirmedKeychainRemovalIsAWarning() {
	s.store.deleteErr = errors.Join(credstore.ErrUnconfirmed)

	s.Require().NoError(s.cmd.Run(context.Background()))

	s.Contains(s.errOut.String(), "could not confirm removal from the OS keychain")
	s.Contains(s.out.String(), "Logged out.")
}

func (s *LogoutSuite) TestOtherDeleteFailureIsAnError() {
	s.store.deleteErr = errors.Join(credstore.ErrUnconfirmed, errors.New("permission denied"))

	err := s.cmd.Run(context.Background())

	s.Require().ErrorContains(err, "removing the stored login")
	s.NotContains(s.out.String(), "Logged out.")
}

func (s *LogoutSuite) TestUnreadableStoredLoginIsRemoved() {
	s.store.stored = credstore.Stored{Unreadable: true}

	s.Require().NoError(s.cmd.Run(context.Background()))

	s.Empty(s.calls)
	s.Equal(1, s.store.deleteCall)
	s.Contains(s.errOut.String(), "unreadable")
}

func (s *LogoutSuite) TestInvalidStoredGatewayURLSkipsTheGateway() {
	s.login().GatewayURL = credstore.NewGatewayURL("http://example.test")

	s.Require().NoError(s.cmd.Run(context.Background()))

	s.Empty(s.calls)
	s.Equal(1, s.store.deleteCall)
	s.Contains(s.errOut.String(), "not valid")
}

func (s *LogoutSuite) TestCommandTakesNoArguments() {
	cmd := NewLogoutCmd()

	s.Require().NoError(cmd.Args(cmd, nil))
	s.Require().Error(cmd.Args(cmd, []string{"x"}))
}

func (s *LogoutSuite) credential(gateway, token string) credstore.Credential {
	return credstore.Credential{
		GatewayURL: credstore.NewGatewayURL(
			gateway,
		),
		Token:     credstore.NewSecret(token),
		ExpiresAt: s.nowTime.Add(time.Hour),
	}
}

func (s *LogoutSuite) login() *credstore.Credential { return &s.store.stored.Logins[0] }

func (s *LogoutSuite) requireNoSecrets(err error) {
	text := s.out.String() + s.errOut.String()
	if err != nil {
		text += err.Error()
	}
	s.NotContains(text, leakProbe)
	s.NotContains(text, otherProbe)
	s.NotContains(text, urlProbe)
}
