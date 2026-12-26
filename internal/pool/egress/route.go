package egress

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"golang.org/x/net/netutil"
)

const (
	routeRequestHeaderBytes = 64 << 10
	routeHeaderTimeout      = 10 * time.Second
)

var agentCredentialHeaders = []string{"Authorization", "Cookie", "X-Api-Key", "Api-Key"}

var routeMethods = []string{
	http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
	http.MethodPatch, http.MethodDelete, http.MethodOptions,
}

type Route struct {
	Name     string `json:"name"`
	Upstream string `json:"upstream"`
	Header   string `json:"header"`
	Prefix   string `json:"prefix,omitempty"`
	Value    string `json:"value"`

	Allow []poolconfig.RouteRule `json:"allow,omitempty"`
}

func (r Route) String() string { return "route " + r.Name }

func (r Route) LogValue() slog.Value { return slog.StringValue(r.String()) }

func (r Route) permits(method, escapedPath string) bool {
	if len(r.Allow) == 0 {
		return true
	}
	if !poolconfig.PlainRoutePath(escapedPath) {
		return false
	}
	return slices.ContainsFunc(r.Allow, func(rule poolconfig.RouteRule) bool {
		return rule.Matches(method, escapedPath)
	})
}

type RouteConfig struct {
	Routes   []Route
	Deny     []netip.Prefix
	Recorder Recorder
	Healthy  func() bool
}

type routeTarget struct {
	proxy  *httputil.ReverseProxy
	host   string
	port   int
	secret string
	route  Route
}

type routeHandler struct {
	routes   map[string]routeTarget
	recorder Recorder
	healthy  func() bool
}

func NewRouteHandler(cfg RouteConfig) (http.Handler, error) {
	h := &routeHandler{
		routes: map[string]routeTarget{}, recorder: cfg.Recorder, healthy: cfg.Healthy,
	}
	for _, route := range cfg.Routes {
		target, err := newRouteTarget(route, cfg.Deny)
		if err != nil {
			return nil, err
		}
		h.routes[route.Name] = target
	}
	return h, nil
}

func newRouteTarget(route Route, deny []netip.Prefix) (routeTarget, error) {
	upstream, err := url.Parse(route.Upstream)
	if err != nil || upstream.Scheme != "https" || upstream.Hostname() == "" {
		return routeTarget{}, errors.New("route upstream must be an https URL")
	}
	port, err := strconv.Atoi(cmp.Or(upstream.Port(), "443"))
	if err != nil {
		return routeTarget{}, errors.New("route upstream port is invalid")
	}
	host := upstream.Hostname()
	policy, err := New(poolconfig.Egress{
		Allow: []poolconfig.AllowRule{{Host: host, Ports: []int{port}}},
	}, deny)
	if err != nil {
		return routeTarget{}, err
	}
	dialer := NewDialer(policy)
	proxy := &httputil.ReverseProxy{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.Dial(ctx, host, port)
			},
			ForceAttemptHTTP2:   true,
			TLSHandshakeTimeout: dialTimeout,
		},
		FlushInterval: -1,
		Rewrite:       rewriteRoute(route, upstream),
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			slog.Warn("pool route upstream failed", "route", route.Name, "error", err.Error())
			http.Error(w, "pool route could not reach its upstream", http.StatusBadGateway)
		},
	}
	return routeTarget{proxy: proxy, host: host, port: port, secret: route.Value, route: route}, nil
}

type scrubbedWriter struct {
	http.ResponseWriter
	secret string
}

func (w scrubbedWriter) WriteHeader(status int) {
	w.scrub()
	w.ResponseWriter.WriteHeader(status)
}

func (w scrubbedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w scrubbedWriter) scrub() {
	header := w.Header()
	header.Del("Set-Cookie")
	echoes := func(value string) bool {
		return w.secret != "" && strings.Contains(value, w.secret)
	}
	for name, values := range header {
		if slices.ContainsFunc(values, echoes) {
			delete(header, name)
		}
	}
}

func rewriteRoute(route Route, upstream *url.URL) func(*httputil.ProxyRequest) {
	return func(req *httputil.ProxyRequest) {
		path := strings.TrimPrefix(req.In.URL.EscapedPath(), "/"+route.Name)
		decoded, err := url.PathUnescape(path)
		if err != nil {
			path, decoded = "", ""
		}
		req.Out.URL = &url.URL{
			Scheme: upstream.Scheme, Host: upstream.Host,
			Path: cmp.Or(decoded, "/"), RawPath: path, RawQuery: req.In.URL.RawQuery,
		}
		req.Out.Host = upstream.Host
		for _, name := range agentCredentialHeaders {
			req.Out.Header.Del(name)
		}
		req.Out.Header.Set(route.Header, route.Prefix+route.Value)
	}
}

func (h *routeHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.healthy != nil && !h.healthy() {
		unavailable(w)
		return
	}
	if !plainRequest(r) {
		http.Error(w, "pool routes take plain requests only", http.StatusBadRequest)
		return
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/"), "/")
	target, ok := h.routes[name]
	if !ok {
		http.Error(w, "no such pool route", http.StatusNotFound)
		return
	}
	upstreamPath := cmp.Or(strings.TrimPrefix(r.URL.EscapedPath(), "/"+name), "/")
	if !target.route.permits(r.Method, upstreamPath) {
		slog.Warn("pool route refused a request outside its allow rules",
			"route", name, "method", r.Method)
		http.Error(w, "pool route does not allow this request", http.StatusForbidden)
		return
	}
	allow := Allow{Host: target.host, Port: target.port}
	if h.recorder != nil && !h.recorder.Allowed(allow) {
		unavailable(w)
		return
	}
	scrubbed := scrubbedWriter{ResponseWriter: w, secret: target.secret}
	target.proxy.ServeHTTP(scrubbed, r)
	scrubbed.scrub()
}

func plainRequest(r *http.Request) bool {
	return slices.Contains(routeMethods, r.Method) && !r.URL.IsAbs() &&
		r.Header.Get("Upgrade") == ""
}

func unavailable(w http.ResponseWriter) {
	http.Error(w, "pool route is unavailable", http.StatusServiceUnavailable)
}

func ServeRoutes(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: routeHeaderTimeout,
		IdleTimeout:       defaultIdleTimeout,
		MaxHeaderBytes:    routeRequestHeaderBytes,
	}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	err := server.Serve(netutil.LimitListener(listener, defaultMaxConns))
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
