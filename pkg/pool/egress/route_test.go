package egress

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/http/httputil"
	"net/textproto"
	"net/url"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/pool/poolconfig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testRoute = "llm"
	testKey   = "secret"
)

func routeFixture(t *testing.T, recorder Recorder) (*routeHandler, *http.Request) {
	t.Helper()
	seen := &http.Request{}
	upstream := httptest.NewTLSServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			*seen = *r.Clone(r.Context())
			w.Header().Set("Set-Cookie", "s=1")
		}))
	t.Cleanup(upstream.Close)
	target, err := url.Parse(upstream.URL)
	require.NoError(t, err)
	route := Route{
		Name: testRoute, Upstream: upstream.URL, Header: "X-Api-Key", Value: testKey,
	}
	proxy := &httputil.ReverseProxy{
		Transport: upstream.Client().Transport,
		Rewrite:   rewriteRoute(route, target),
	}
	return &routeHandler{
		routes:   map[string]routeTarget{testRoute: {proxy: proxy, host: "h", port: 443}},
		recorder: recorder,
	}, seen
}

func TestRouteAddsTheKeyAndDropsAgentCredentials(t *testing.T) {
	handler, seen := routeFixture(t, nil)
	req := httptest.NewRequest(http.MethodPost, "/llm/v1/a%2Fb?x=1", http.NoBody)
	req.Header.Set("x-api-key", "mine")
	req.Header.Set("Authorization", "Bearer mine")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	require.Equal(t, http.StatusOK, res.Code)
	assert.Equal(t, "/v1/a%2Fb", seen.URL.EscapedPath())
	assert.Equal(t, "x=1", seen.URL.RawQuery)
	assert.Equal(t, []string{"secret"}, seen.Header.Values("X-Api-Key"))
	assert.Empty(t, seen.Header.Get("Authorization"))
}

func TestRouteRefusals(t *testing.T) {
	handler, seen := routeFixture(t, nil)
	for target, code := range map[string]int{
		"/other/v1": http.StatusNotFound, "/llmx": http.StatusNotFound,
		"http://elsewhere.example/llm": http.StatusBadRequest,
	} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, target, http.NoBody))
		assert.Equal(t, code, res.Code, target)
	}
	assert.Nil(t, seen.URL)
}

func TestRouteNeedsAPublicHTTPSUpstream(t *testing.T) {
	_, err := NewRouteHandler(RouteConfig{
		Routes: []Route{{Name: "a", Upstream: "http://api.example.com"}},
	})
	require.Error(t, err)
}

func TestRouteRefusesMethodsThatEchoTheRequest(t *testing.T) {
	handler, seen := routeFixture(t, nil)
	for _, method := range []string{http.MethodTrace, "TRACK", http.MethodConnect, "DEBUG"} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(method, "/llm/v1", http.NoBody))
		assert.Equal(t, http.StatusBadRequest, res.Code, method)
	}
	assert.Nil(t, seen.URL)
}

func TestRouteDropsHeadersAndTrailersThatEchoTheKey(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Early", "Bearer secret")
			w.WriteHeader(http.StatusEarlyHints)
			w.Header().Del("X-Early")
			w.Header().Set("Trailer", "X-Tail")
			w.Header().Set("X-Echo", "Bearer secret")
			w.Header().Set("X-Other", "ok")
			w.Header().Set("Set-Cookie", "a=1")
			_, _ = w.Write([]byte("body"))
			w.Header().Set("X-Tail", "secret")
			w.Header().Set(http.TrailerPrefix+"X-Late", "secret")
		}))
	t.Cleanup(upstream.Close)
	target, err := url.Parse(upstream.URL)
	require.NoError(t, err)
	route := Route{Name: testRoute, Upstream: upstream.URL, Header: "X-Api-Key", Value: testKey}
	proxy := &httputil.ReverseProxy{
		Transport: upstream.Client().Transport, Rewrite: rewriteRoute(route, target),
	}
	front := httptest.NewServer(&routeHandler{routes: map[string]routeTarget{
		route.Name: {proxy: proxy, host: "h", port: 443, secret: route.Value},
	}})
	t.Cleanup(front.Close)

	var early []string
	trace := &httptrace.ClientTrace{
		Got1xxResponse: func(_ int, header textproto.MIMEHeader) error {
			early = append(early, header.Get("X-Early"))
			return nil
		},
	}
	req, err := http.NewRequestWithContext(
		httptrace.WithClientTrace(
			t.Context(),
			trace,
		),
		http.MethodGet,
		front.URL+"/"+testRoute,
		http.NoBody,
	)
	require.NoError(t, err)
	res, err := front.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)

	assert.Equal(t, "body", string(body))
	assert.Equal(t, []string{""}, early)
	assert.Equal(t, "ok", res.Header.Get("X-Other"))
	assert.Empty(t, res.Header.Get("X-Echo"))
	assert.Empty(t, res.Header.Get("Set-Cookie"))
	for name, values := range res.Trailer {
		assert.NotContains(t, strings.Join(values, ""), "secret", name)
	}
}

func TestRouteAllowRulesLimitMethodAndPath(t *testing.T) {
	handler, seen := routeFixture(t, nil)
	target := handler.routes[testRoute]
	target.route = Route{Allow: []poolconfig.RouteRule{
		{Methods: []string{http.MethodPost}, Paths: []string{"/v1/messages"}},
		{Paths: []string{"/v1/models/*"}},
	}}
	handler.routes[testRoute] = target
	cases := []struct {
		method, target string
		code           int
	}{
		{http.MethodPost, "/llm/v1/messages?beta=1", http.StatusOK},
		{http.MethodGet, "/llm/v1/models/a/b", http.StatusOK},
		{http.MethodDelete, "/llm/v1/models/a", http.StatusOK},
		{http.MethodGet, "/llm/v1/messages", http.StatusForbidden},
		{http.MethodPost, "/llm/v1/messages/batches", http.StatusForbidden},
		{http.MethodPost, "/llm/v1/messagesx", http.StatusForbidden},
		{http.MethodGet, "/llm/v1/models", http.StatusForbidden},
		{http.MethodGet, "/llm/v1/models/../keys", http.StatusForbidden},
		{http.MethodGet, "/llm/v1/models/%2e%2e/keys", http.StatusForbidden},
		{http.MethodGet, "/llm/v1/models/a%2Fb", http.StatusForbidden},
		{http.MethodGet, "/llm/v1/models//a", http.StatusForbidden},
		{http.MethodGet, "/llm/v1/models/./a", http.StatusForbidden},
		{http.MethodGet, `/llm/v1/models/..\keys`, http.StatusForbidden},
		{http.MethodGet, "/llm", http.StatusForbidden},
	}
	for _, c := range cases {
		*seen = http.Request{}
		req := httptest.NewRequest(c.method, "/", http.NoBody)
		parsed, err := url.ParseRequestURI(c.target)
		require.NoError(t, err, c.target)
		req.URL = parsed
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		assert.Equal(t, c.code, res.Code, c.method+" "+c.target)
		assert.Equal(t, c.code == http.StatusOK, seen.URL != nil, c.method+" "+c.target)
	}
}

func TestRouteWithoutAllowRulesForwardsEverything(t *testing.T) {
	assert.True(t, Route{}.permits(http.MethodDelete, "/a/%2e%2e/b"))
}
