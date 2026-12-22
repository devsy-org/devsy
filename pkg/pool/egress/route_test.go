package egress

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
		Name: "llm", Upstream: upstream.URL, Header: "X-Api-Key", Value: "secret",
	}
	proxy := &httputil.ReverseProxy{
		Transport: upstream.Client().Transport,
		Rewrite:   rewriteRoute(route, target),
	}
	return &routeHandler{
		routes:   map[string]routeTarget{"llm": {proxy: proxy, host: "h", port: 443}},
		recorder: recorder,
	}, seen
}

func TestRouteAddsTheKeyAndDropsAgentCredentials(t *testing.T) {
	handler, seen := routeFixture(t, nil)
	req := httptest.NewRequest(http.MethodPost, "/llm/v1/a%2Fb?x=1", nil)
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
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, target, nil))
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
		handler.ServeHTTP(res, httptest.NewRequest(method, "/llm/v1", nil))
		assert.Equal(t, http.StatusBadRequest, res.Code, method)
	}
	assert.Nil(t, seen.URL)
}

func TestRouteDropsResponseHeadersThatEchoTheKey(t *testing.T) {
	res := &http.Response{Header: http.Header{
		"X-Echo": {"ok", "Bearer secret"}, "X-Other": {"ok"}, "Set-Cookie": {"a=1"},
	}}
	require.NoError(t, scrubResponse("secret")(res))
	assert.Equal(t, http.Header{"X-Other": {"ok"}}, res.Header)
}
