package platformclient

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
)

type SafetySuite struct {
	suite.Suite
}

func TestSafetySuite(t *testing.T) {
	suite.Run(t, new(SafetySuite))
}

func (s *SafetySuite) TestRetryAfterIsReportedInFullUpToTheCap() {
	s.Equal(maxRetryAfter, retryAfter("9223372037"))
	s.Equal(maxRetryAfter, retryAfter("999999999"))
	s.Equal(maxRetryAfter, retryAfter("99999999999999999999"))
	s.Equal(time.Duration(0), retryAfter("999999999999999999999"))
	s.Equal(time.Duration(0), retryAfter("-5"))
	s.Equal(time.Duration(0), retryAfter("soon"))
	s.Equal(7*time.Second, retryAfter(" 7 "))
	s.Equal(time.Hour, retryAfter("3600"))
}

func (s *SafetySuite) TestRetryAfterSecondsKeepsLargeWaitsInFull() {
	s.Equal("900", retryAfterSeconds("900"))
	s.Equal("999999999", retryAfterSeconds(" 999999999 "))
	s.Equal("99999999999999999999", retryAfterSeconds("99999999999999999999"))
	s.Equal("7", retryAfterSeconds("0007"))
	s.Empty(retryAfterSeconds("0"))
	s.Empty(retryAfterSeconds("-5"))
	s.Empty(retryAfterSeconds("1e3"))
	s.Empty(retryAfterSeconds("999999999999999999999"))
	s.Empty(retryAfterSeconds(""))
}

func (s *SafetySuite) TestTransportErrorsDoNotQuoteTheGateway() {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = conn.Write([]byte("HTTP/1.1 synthetic-gateway-marker OK\r\n\r\n"))
	}()
	client := New("http://"+listener.Addr().String(), nil)

	_, err = client.Login(context.Background(), "a@example.test", "pw")

	s.Require().Error(err)
	s.NotContains(err.Error(), "synthetic-gateway-marker")
	var urlErr *url.Error
	s.Require().ErrorAs(err, &urlErr)
}

func (s *SafetySuite) TestCanceledAndSlowRequestsKeepTheirCause() {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := New("http://127.0.0.1:1", nil)

	_, err := client.Login(ctx, "a@example.test", "pw")

	s.Require().ErrorIs(err, context.Canceled)
	s.Contains(err.Error(), "request canceled")
}

func (s *SafetySuite) TestRetryAfterReadsAnHTTPDate() {
	at := time.Now().Add(2 * time.Minute).UTC().Format(http.TimeFormat)
	got := retryAfter(at)
	s.Greater(got, 110*time.Second)
	s.LessOrEqual(got, 120*time.Second)
	s.Equal(time.Duration(0), retryAfter(time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat)))
}

func (s *SafetySuite) TestUndecodableResponsesDoNotQuoteTheGateway() {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"expires_at":"canary-9f3"}`))
	}))
	s.T().Cleanup(srv.Close)
	client := New(srv.URL, nil)

	_, err := client.Login(context.Background(), "a@example.test", "pw")

	s.Require().Error(err)
	s.NotContains(err.Error(), "canary-9f3")
}

func (s *SafetySuite) TestInvisibleFormatCharactersAreDropped() {
	s.Equal("abc", printable("a\u202eb\u200bc"))
}

func (s *SafetySuite) TestErrorTextIsPrintable() {
	body, err := json.Marshal(map[string]any{"error": map[string]string{
		"code":    "bad\x1b[2Jcode",
		"message": "line1\r\nline2\x07 " + strings.Repeat("x", 500),
	}})
	s.Require().NoError(err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	err = New(srv.URL, nil).Logout(context.Background(), "tok")

	var apiErr *APIError
	s.Require().ErrorAs(err, &apiErr)
	s.NotContains(apiErr.Code, "\x1b")
	s.True(strings.HasPrefix(apiErr.Message, "line1 line2 x"))
	s.LessOrEqual(len([]rune(apiErr.Message)), maxErrorText)
	for _, r := range apiErr.Message + apiErr.Code {
		s.GreaterOrEqual(r, ' ')
	}
}

func (s *SafetySuite) TestNormalizeURLAllowsPlainHTTPOnlyForLoopback() {
	for _, raw := range []string{
		"http://localhost:8080", "http://LOCALHOST", "http://127.0.0.1:1", "http://[::1]:80",
		testGateway,
	} {
		_, err := NormalizeURL(raw)
		s.Require().NoError(err, raw)
	}
	for _, raw := range []string{
		"http://gw.example.test", "http://10.0.0.5:8080", "http://localhost.example.test",
	} {
		_, err := NormalizeURL(raw)
		s.Require().ErrorContains(err, "https", raw)
	}
}

func (s *SafetySuite) TestNormalizeURLDropsEmptyQueryAndFragment() {
	for raw, want := range map[string]string{
		"http://localhost:1/?":        "http://localhost:1",
		"https://gw.example.test/a?#": "https://gw.example.test/a",
		"https://gw.example.test/#x":  testGateway,
	} {
		got, err := NormalizeURL(raw)
		s.Require().NoError(err, raw)
		s.Equal(want, got, raw)
	}
}

func (s *SafetySuite) TestNormalizeURLErrorsDoNotEchoInput() {
	for _, raw := range []string{
		"ftp://u:secretpw@h/", "http://u:secretpw@h:bad/", "https://u:secretpw@h/",
		"secretpw", "http://secretpw@",
	} {
		_, err := NormalizeURL(raw)
		s.Require().Error(err, raw)
		s.NotContains(err.Error(), "secretpw", raw)
	}
}

func (s *SafetySuite) TestSuppliedClientNeverFollowsRedirects() {
	var followed atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		followed.Store(true)
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	own := &http.Client{Timeout: time.Minute}

	_, err := New(srv.URL, own).Login(context.Background(), "a@example.test", "pw")

	s.Require().Error(err)
	s.False(followed.Load(), "the password body must not be replayed to a redirect target")
	s.Nil(own.CheckRedirect, "the caller's client must not be modified")
}

func (s *SafetySuite) TestEmptyTokenFailsBeforeAnyRequest() {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}))
	defer srv.Close()
	c := New(srv.URL, nil)

	s.Require().ErrorIs(c.Logout(context.Background(), ""), errTokenRequired)
	_, err := c.ListOrgs(context.Background(), "")
	s.Require().ErrorIs(err, errTokenRequired)
	s.Zero(calls.Load())
}

func (s *SafetySuite) TestLoginWithoutExpiryIsAnError() {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"token":"tok","user_id":"u1"}`))
	}))
	defer srv.Close()

	_, err := New(srv.URL, nil).Login(context.Background(), "a@example.test", "pw")

	s.Require().Error(err)
}

func (s *SafetySuite) TestOversizedResponseIsAnError() {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"orgs":[],"pad":"` + strings.Repeat("x", maxResponseBytes) + `"}`))
	}))
	defer srv.Close()

	_, err := New(srv.URL, nil).ListOrgs(context.Background(), "tok")

	s.Require().ErrorIs(err, errResponseTooBig)
}

func (s *SafetySuite) TestOversizedErrorBodyKeepsTheStatusAndDropsTheText() {
	for _, status := range []int{
		http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusInternalServerError,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(status)
			// A whole error object comes first, so a client that kept the body would parse it.
			body := `{"error":{"code":"marker","message":"marker"}}`
			_, _ = w.Write([]byte(body + strings.Repeat(" ", maxResponseBytes)))
		}))

		err := New(srv.URL, nil).Logout(context.Background(), "tok")
		srv.Close()

		var apiErr *APIError
		s.Require().ErrorAs(err, &apiErr, status)
		s.NotErrorIs(err, errResponseTooBig, status)
		s.Equal(status, apiErr.Status)
		s.Empty(apiErr.Message, status)
		s.Empty(apiErr.Code, status)
		s.Equal(status == http.StatusUnauthorized, IsUnauthorized(err), status)
		s.Equal("7", apiErr.RetryAfterSeconds, status)
	}
}

func (s *SafetySuite) TestListOrgsRejectsRepeatedCursor() {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"orgs":[],"next_cursor":"same"}`))
	}))
	defer srv.Close()

	_, err := New(srv.URL, nil).ListOrgs(context.Background(), "tok")

	s.Require().ErrorIs(err, errUnexpectedPages)
}

func (s *SafetySuite) TestListOrgsRejectsOversizedPage() {
	orgs := make([]Org, orgPageSize+1)
	body, err := json.Marshal(orgPage{Orgs: orgs})
	s.Require().NoError(err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	_, err = New(srv.URL, nil).ListOrgs(context.Background(), "tok")

	s.Require().ErrorIs(err, errUnexpectedPages)
}
