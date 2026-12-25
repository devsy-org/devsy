package login

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/platformclient/credstore"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

const (
	probeSession = "sess_canary-token-91d2"
	probeSecret  = "canary-canary-canary"
	userEmail    = "ada@example.test"
)

type fakeStore struct {
	saved   []credstore.Credential
	saveErr error
	warning string
	// previous is what Load returns. Nil means no stored login.
	previous *credstore.Credential
	loadErr  error
	events   *[]string
}

func (f *fakeStore) Load() (credstore.Credential, error) {
	switch {
	case f.loadErr != nil:
		return credstore.Credential{}, f.loadErr
	case f.previous == nil:
		return credstore.Credential{}, credstore.ErrNotLoggedIn
	}
	return *f.previous, nil
}

func (f *fakeStore) Save(cred credstore.Credential) (string, error) {
	if f.saveErr != nil {
		return "", f.saveErr
	}
	if f.events != nil {
		*f.events = append(*f.events, "save")
	}
	f.saved = append(f.saved, cred)
	return f.warning, nil
}

// echoBody is an error response that repeats the password and the token, as a
// careless gateway could.
const echoBody = `{"error":{"code":"` + probeSession + `","message":"bad request ` +
	probeSecret + ` ` + probeSession + `"}}`

type fakeGateway struct {
	loginStatus  int
	loginBody    string
	retryAfter   string
	orgsStatus   int
	onOrgs       func(*http.Request)
	orgs         string
	loginBodies  []map[string]string
	logoutTokens []string
	orgsTokens   []string
	// logoutStatus maps an Authorization header to the logout status to answer.
	logoutStatus map[string]int
	logoutBody   string
	events       []string
}

func (g *fakeGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/v1/auth/login":
		g.serveLogin(w, r)
	case "/v1/orgs":
		g.orgsTokens = append(g.orgsTokens, r.Header.Get("Authorization"))
		if g.onOrgs != nil {
			g.onOrgs(r)
		}
		if g.orgsStatus != 0 {
			w.WriteHeader(g.orgsStatus)
			_, _ = w.Write([]byte(echoBody))
			return
		}
		_, _ = w.Write([]byte(g.orgs))
	case "/v1/auth/logout":
		bearer := r.Header.Get("Authorization")
		g.logoutTokens = append(g.logoutTokens, bearer)
		g.events = append(g.events, "logout "+bearer)
		if status := g.logoutStatus[bearer]; status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(g.logoutBody))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (g *fakeGateway) serveLogin(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	g.loginBodies = append(g.loginBodies, body)
	g.events = append(g.events, "login")
	if g.loginStatus != 0 {
		if g.loginStatus == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", g.retryAfter)
		}
		w.WriteHeader(g.loginStatus)
		_, _ = w.Write([]byte(echoBody))
		return
	}
	if g.loginBody != "" {
		_, _ = w.Write([]byte(g.loginBody))
		return
	}
	_, _ = w.Write([]byte(`{"token":"` + probeSession +
		`","expires_at":"2030-01-02T03:04:05Z","user_id":"u1"}`))
}

type LoginSuite struct {
	suite.Suite
	gateway *fakeGateway
	server  *httptest.Server
	store   *fakeStore
	out     *bytes.Buffer
	errOut  *bytes.Buffer
	cmd     *Cmd
}

func TestLoginSuite(t *testing.T) {
	suite.Run(t, new(LoginSuite))
}

func (s *LoginSuite) SetupTest() {
	s.gateway = &fakeGateway{
		orgs:       `{"orgs":[{"id":"o1","name":"Acme","role":"admin"}]}`,
		retryAfter: "42",
	}
	s.server = httptest.NewServer(s.gateway)
	s.T().Cleanup(s.server.Close)
	s.store = &fakeStore{events: &s.gateway.events}
	s.out, s.errOut = &bytes.Buffer{}, &bytes.Buffer{}
	s.cmd = &Cmd{
		In:     strings.NewReader(userEmail + "\n" + probeSecret + "\n"),
		Out:    s.out,
		ErrOut: s.errOut,
		Store:  s.store,
	}
}

func (s *LoginSuite) TestSingleOrgIsStored() {
	err := s.run()

	s.Require().NoError(err)
	s.Require().Len(s.store.saved, 1)
	saved := s.store.saved[0]
	s.Equal(s.server.URL, saved.GatewayURL.Reveal())
	s.Equal(probeSession, saved.Token.Reveal())
	s.Equal("o1", saved.OrgID)
	s.Equal("u1", saved.UserID)
	s.True(saved.ExpiresAt.Equal(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)))
	s.Contains(s.out.String(), "Logged in as "+userEmail)
	s.Contains(s.out.String(), "Organization: Acme")
	s.Equal(
		[]map[string]string{{"email": userEmail, "password": probeSecret}},
		s.gateway.loginBodies,
	)
	s.Equal([]string{"Bearer " + probeSession}, s.gateway.orgsTokens)
	s.Empty(s.gateway.logoutTokens)
	s.requireNoSecrets(err)
}

func (s *LoginSuite) TestSeveralOrgsStoreNoneAndListThem() {
	s.gateway.orgs = `{"orgs":[{"id":"o1","name":"Acme","role":"admin"},` +
		`{"id":"o2","name":"Beta","role":"member"}]}`

	err := s.run()

	s.Require().NoError(err)
	s.Require().Len(s.store.saved, 1)
	s.Empty(s.store.saved[0].OrgID)
	s.Contains(s.out.String(), "pass --org to choose one")
	s.Contains(s.out.String(), "Acme (id o1, role admin)")
	s.Contains(s.out.String(), "Beta (id o2, role member)")
	s.requireNoSecrets(err)
}

func (s *LoginSuite) TestNoOrgsStoresTheLoginWithoutOne() {
	s.gateway.orgs = `{"orgs":[]}`

	s.Require().NoError(s.run())

	s.Require().Len(s.store.saved, 1)
	s.Empty(s.store.saved[0].OrgID)
	s.Contains(s.out.String(), "no organizations")
}

func (s *LoginSuite) TestOrgFlagMatchesByIDAndByName() {
	s.gateway.orgs = `{"orgs":[{"id":"o1","name":"Acme","role":"admin"},` +
		`{"id":"o2","name":"Beta","role":"member"}]}`
	for selector, want := range map[string]string{"o2": "o2", "Beta": "o2", "o1": "o1"} {
		s.store.saved = nil
		s.cmd.Org = selector
		s.cmd.In = strings.NewReader(userEmail + "\n" + probeSecret + "\n")

		s.Require().NoError(s.run(), selector)

		s.Require().Len(s.store.saved, 1, selector)
		s.Equal(want, s.store.saved[0].OrgID, selector)
	}
}

func (s *LoginSuite) TestOrgFlagIDWinsOverANameThatMatchesAnotherOrg() {
	s.gateway.orgs = `{"orgs":[{"id":"o1","name":"o2","role":"admin"},` +
		`{"id":"o2","name":"Beta","role":"member"}]}`
	s.cmd.Org = "o2"

	s.Require().NoError(s.run())

	s.Equal("o2", s.store.saved[0].OrgID)
}

func (s *LoginSuite) TestOrgFlagFailuresSaveNothingAndEndTheNewSession() {
	s.gateway.orgs = `{"orgs":[{"id":"o1","name":"Dup","role":"admin"},` +
		`{"id":"o2","name":"Dup","role":"member"}]}`
	for selector, message := range map[string]string{
		"missing": "not found",
		"Dup":     "pass the organization ID",
	} {
		s.store.saved, s.gateway.logoutTokens = nil, nil
		s.cmd.Org = selector
		s.cmd.In = strings.NewReader(userEmail + "\n" + probeSecret + "\n")

		err := s.run()

		s.Require().Error(err, selector)
		s.Contains(err.Error(), message, selector)
		s.Empty(s.store.saved, selector)
		s.Equal([]string{"Bearer " + probeSession}, s.gateway.logoutTokens, selector)
		s.requireNoSecrets(err)
	}
}

func (s *LoginSuite) TestOrgListFailureSavesNothingAndEndsTheNewSession() {
	s.gateway.orgsStatus = http.StatusInternalServerError

	err := s.run()

	s.Require().Error(err)
	s.Contains(err.Error(), "listing organizations")
	s.Empty(s.store.saved)
	s.Equal([]string{"Bearer " + probeSession}, s.gateway.logoutTokens)
	s.requireNoSecrets(err)
}

func (s *LoginSuite) TestSaveFailureEndsTheNewSession() {
	s.store.saveErr = errors.New("disk full")

	err := s.run()

	s.Require().ErrorContains(err, "saving login")
	s.Equal([]string{"Bearer " + probeSession}, s.gateway.logoutTokens)
	s.NotContains(s.out.String(), "Logged in")
	s.requireNoSecrets(err)
}

func (s *LoginSuite) TestSaveWarningIsPrintedEveryTime() {
	s.store.warning = "OS keychain not used; the session token is stored in /home/u/gateway-credentials.json"

	s.Require().NoError(s.run())

	s.Contains(s.errOut.String(), "warning: OS keychain not used")
	s.requireNoSecrets(nil)
}

func (s *LoginSuite) TestRejectedLoginExplainsWithoutTheGatewayText() {
	s.gateway.loginStatus = http.StatusUnauthorized

	err := s.run()

	s.Require().ErrorContains(err, "did not accept that email and password")
	s.Empty(s.store.saved)
	s.Empty(s.gateway.orgsTokens)
	s.requireNoSecrets(err)
}

func (s *LoginSuite) TestRateLimitedLoginShowsRetryAfter() {
	s.gateway.loginStatus = http.StatusTooManyRequests

	err := s.run()

	s.Require().ErrorContains(err, "retry after 42s")
	s.Empty(s.store.saved)
	s.requireNoSecrets(err)
}

func (s *LoginSuite) TestRateLimitShowsTheFullWaitTheGatewayAsked() {
	s.gateway.loginStatus = http.StatusTooManyRequests
	s.gateway.retryAfter = "900"

	err := s.run()

	s.Require().ErrorContains(err, "retry after 900s")
}

func (s *LoginSuite) TestRateLimitShowsLargeWaitsInFull() {
	for _, wait := range []string{"999999999", "99999999999999999999"} {
		s.gateway.loginStatus = http.StatusTooManyRequests
		s.gateway.retryAfter = wait
		s.cmd.In = strings.NewReader(userEmail + "\n" + probeSecret + "\n")

		err := s.run()

		s.Require().ErrorContains(err, "retry after "+wait+"s", wait)
	}
}

func (s *LoginSuite) TestRateLimitAcceptsAnHTTPDateWait() {
	s.gateway.loginStatus = http.StatusTooManyRequests
	s.gateway.retryAfter = time.Now().Add(10 * time.Minute).UTC().Format(http.TimeFormat)

	err := s.run()

	s.Require().ErrorContains(err, "retry after ")
	s.Regexp(`retry after (59\d|60\d)s`, err.Error())
}

func (s *LoginSuite) TestMalformedLoginResponseIsNotRepeated() {
	s.gateway.loginBody = `{"token":"t","expires_at":"` + probeSession + `","user_id":"u1"}`

	err := s.run()

	s.Require().ErrorContains(err, "could not be decoded")
	s.Empty(s.store.saved)
	s.requireNoSecrets(err)
}

func orgsBody(t *testing.T, ids ...string) string {
	t.Helper()
	orgs := make([]map[string]string, 0, len(ids))
	for _, id := range ids {
		orgs = append(orgs, map[string]string{"id": id, "name": "Acme", "role": "r"})
	}
	body, err := json.Marshal(map[string]any{"orgs": orgs})
	require.NoError(t, err)
	return string(body)
}

func (s *LoginSuite) TestOrgIDsOutsideTheAllowlistAreRefusedAndEndTheNewSession() {
	bad := []string{
		"", ".", "..", "../admin", "a/b", "x?y=1#z", "%2e%2e%2f", "a b", `a\b`,
		"https://evil.test/", "o\x1b[2J", "caf\u00e9", "a\n", strings.Repeat("x", 129),
		"a\x00b", "\u0430dmin", "\uff0e\uff0e", "a\u2215b",
	}
	for _, id := range bad {
		s.store.saved, s.gateway.logoutTokens = nil, nil
		s.gateway.orgs = orgsBody(s.T(), id)
		s.cmd.In = strings.NewReader(userEmail + "\n" + probeSecret + "\n")

		err := s.run()

		s.Require().ErrorContains(err, "invalid organization list", id)
		if id != "" {
			s.NotContains(err.Error(), id)
		}
		s.Empty(s.store.saved, id)
		s.Equal([]string{"Bearer " + probeSession}, s.gateway.logoutTokens, id)
	}
}

func (s *LoginSuite) TestRepeatedOrgIDsAreRefusedAndEndTheNewSession() {
	s.gateway.orgs = orgsBody(s.T(), "o1", "o1")

	err := s.run()

	s.Require().ErrorContains(err, "invalid organization list")
	s.Empty(s.store.saved)
	s.Equal([]string{"Bearer " + probeSession}, s.gateway.logoutTokens)
}

func (s *LoginSuite) TestOrgIDsInsideTheAllowlistAreStored() {
	good := []string{
		"0b6c9a5e-2f4d-4c3a-9d1e-7a8b9c0d1e2f", "acme-labs_1.x", "A", "..a", "a..", "x.y",
		strings.Repeat("x", 128),
	}
	for _, id := range good {
		s.store.saved = nil
		s.gateway.orgs = orgsBody(s.T(), id)
		s.cmd.In = strings.NewReader(userEmail + "\n" + probeSecret + "\n")

		s.Require().NoError(s.run(), id)

		s.Require().Len(s.store.saved, 1, id)
		s.Equal(id, s.store.saved[0].OrgID)
	}
}

func (s *LoginSuite) TestFailuresDoNotPrintTheUsageBlock() {
	var out, errOut bytes.Buffer
	loginCmd := NewLoginCmd()
	loginCmd.SetIn(strings.NewReader(""))
	loginCmd.SetOut(&out)
	loginCmd.SetErr(&errOut)
	loginCmd.SetArgs([]string{s.server.URL})

	err := loginCmd.Execute()

	s.Require().Error(err)
	s.NotContains(out.String()+errOut.String(), "Usage:")
}

func (s *LoginSuite) TestPasswordIsReadWithoutEchoWhenInputIsATerminal() {
	s.cmd.In = strings.NewReader(userEmail + "\n")
	s.cmd.readSecret = func() (string, error) { return probeSecret, nil }

	err := s.run()

	s.Require().NoError(err)
	s.Equal(probeSecret, s.gateway.loginBodies[0]["password"])
	s.Contains(s.errOut.String(), "Password: ")
	s.requireNoSecrets(err)
}

func (s *LoginSuite) TestEmptyEmailOrPasswordIsRefusedBeforeTheGatewayIsCalled() {
	for _, input := range []string{"\n", userEmail + "\n\n", "", userEmail + "\n"} {
		s.cmd.In = strings.NewReader(input)

		s.Require().Error(s.run(), input)
	}
	s.Empty(s.gateway.loginBodies)
}

func (s *LoginSuite) TestPasswordKeepsSurroundingSpaces() {
	s.cmd.In = strings.NewReader(userEmail + "\n  spaced pass  \r\n")

	s.Require().NoError(s.run())

	s.Equal("  spaced pass  ", s.gateway.loginBodies[0]["password"])
}

func (s *LoginSuite) TestBadGatewayURLIsRefusedWithoutEchoingIt() {
	err := s.cmd.Run(context.Background(), "http://example.test/"+probeSecret)

	s.Require().Error(err)
	s.NotContains(err.Error(), probeSecret)
	s.Empty(s.gateway.loginBodies)
}

func (s *LoginSuite) TestOrgNamesFromTheGatewayAreSafeToPrint() {
	s.gateway.orgs = `{"orgs":[{"id":"o1","name":"Acme\u001b[31m","role":"admin"},` +
		`{"id":"o2","name":"Beta","role":"member"}]}`

	s.Require().NoError(s.run())

	s.NotContains(s.out.String(), "\x1b")
}

func (s *LoginSuite) TestCommandDescribesInvitesAndOrgFlag() {
	cmd := NewLoginCmd()

	s.Contains(cmd.Long, "Accounts come by invite")
	s.NotNil(cmd.Flags().Lookup("org"))
	s.Require().Error(cmd.Args(cmd, nil))
	s.Require().NoError(cmd.Args(cmd, []string{"https://gw.example.test"}))
}

func (s *LoginSuite) run() error {
	return s.cmd.Run(context.Background(), s.server.URL)
}

func (s *LoginSuite) allOutput() string { return s.out.String() + s.errOut.String() }

func (s *LoginSuite) requireNoSecrets(err error) {
	text := s.allOutput()
	if err != nil {
		text += err.Error()
	}
	s.NotContains(text, probeSession)
	s.NotContains(text, probeSecret)
}
