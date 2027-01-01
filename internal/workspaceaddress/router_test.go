package workspaceaddress

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

const (
	testHost        = "api.localhost:15080"
	headerOrigin    = "Origin"
	headerUpgrade   = "Upgrade"
	headerFetchSite = "Sec-Fetch-Site"
)

type fakeConn struct {
	address string
	done    chan struct{}
	once    sync.Once
}

func (c *fakeConn) DialContext(ctx context.Context, network, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, network, c.address)
}

func (c *fakeConn) Output(string) ([]byte, error) {
	return []byte("  0: 0100007F:0BB8 00000000:0000 0A 0:0 0:0 0 0 0 1 1 0\n"), nil
}

func (c *fakeConn) Done() <-chan struct{} { return c.done }

func (c *fakeConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return nil
}

type twoPortConn struct{ fakeConn }

func (c *twoPortConn) Output(string) ([]byte, error) {
	return []byte("  0: 0100007F:0BB8 00000000:0000 0A 0:0 0:0 0 0 0 1 1 0\n" +
		"  1: 0100007F:0FA0 00000000:0000 0A 0:0 0:0 0 0 0 1 1 0\n"), nil
}

type stuckConn struct {
	fakeConn
	scanning atomic.Bool
}

func (c *stuckConn) Output(string) ([]byte, error) {
	c.scanning.Store(true)
	<-c.done
	return nil, errors.New("closed")
}

type RouterSuite struct {
	suite.Suite
	handle http.HandlerFunc
	app    *httptest.Server
	router *Router
	record Record

	mu      sync.Mutex
	tracked []*fakeConn
	dials   []Purpose
}

func TestRouterSuite(t *testing.T) { suite.Run(t, new(RouterSuite)) }

func (s *RouterSuite) SetupTest() {
	s.app = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.handle != nil {
			s.handle(w, r)
			return
		}
		_, _ = io.WriteString(w, "app saw "+r.Host) // #nosec G705 -- test server
	}))
	s.T().Cleanup(s.app.Close)
	registry := Registry{dir: filepath.Join(s.T().TempDir(), "addresses")}
	record, err := registry.Register(context.Background(), "default", "api")
	s.Require().NoError(err)
	s.record, s.tracked, s.dials, s.handle = record, nil, nil, nil
	s.router = NewRouter(registry, s.connect, DefaultPort)
	s.T().Cleanup(s.router.endpoints.closeAll)
}

func (s *RouterSuite) TestProxiesARegisteredWorkspaceAndKeepsTheHost() {
	for _, host := range []string{testHost, "3000.api.localhost:15080"} {
		response := s.get(host)
		s.Equal(http.StatusOK, response.Code, host)
		s.Equal("app saw "+host, response.Body.String())
	}
}

func (s *RouterSuite) TestRefusesOtherHostsWithoutConnecting() {
	for _, host := range []string{
		"", "api.localhost", "api.localhost:80", "localhost:15080", "127.0.0.1:15080",
		"api.evil.example:15080", "api.localhost.evil.example:15080",
		"other.localhost:15080", "a.b.api.localhost:15080",
	} {
		s.Equal(http.StatusMisdirectedRequest, s.get(host).Code, host)
	}
	s.Empty(s.dials)
}

func (s *RouterSuite) TestTheActivityHoldExistsBeforeTheRequestIsForwarded() {
	var held []int
	s.handle = func(http.ResponseWriter, *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		held = append(held, len(s.tracked))
	}
	s.get(testHost)
	s.get(testHost)
	s.Equal([]int{1, 1}, held)
	s.ElementsMatch([]Purpose{Forwarding, Heartbeat}, s.dials)
}

func (s *RouterSuite) TestADeadActivityHoldIsReplaced() {
	s.get(testHost)
	s.Require().NoError(s.heartbeat(0).Close())
	s.get(testHost)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Require().Len(s.tracked, 2)
	s.True(alive(s.tracked[1]))
}

func (s *RouterSuite) TestStreamsAndUpgradesDoNotHoldTheWorkspace() {
	release := make(chan struct{})
	s.handle = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(headerUpgrade) != "" {
			w.Header().Set("Connection", headerUpgrade)
			w.Header().Set(headerUpgrade, "websocket")
			w.WriteHeader(http.StatusSwitchingProtocols)
		} else {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		_ = http.NewResponseController(w).Flush()
		<-release
	}
	front := httptest.NewServer(s.router)
	s.T().Cleanup(front.Close)
	s.T().Cleanup(func() { close(release) })
	s.router.endpoints.get(s.record, s.connect).activity.linger = time.Millisecond
	for i, headers := range []map[string]string{
		nil, {"Connection": headerUpgrade, headerUpgrade: "websocket"},
	} {
		request, err := http.NewRequest(http.MethodGet, front.URL, http.NoBody)
		s.Require().NoError(err)
		request.Host = testHost
		for key, value := range headers {
			request.Header.Set(key, value)
		}
		response, err := front.Client().Do(request)
		s.Require().NoError(err)
		s.T().Cleanup(func() { _ = response.Body.Close() })
		s.Eventually(func() bool {
			return !alive(s.heartbeat(i))
		}, time.Second, time.Millisecond, headers)
	}
}

func (s *RouterSuite) TestRefusesStateChangesFromOtherWebsites() {
	forwarded := 0
	s.handle = func(http.ResponseWriter, *http.Request) { forwarded++ }
	fallbackOrigin := "http://127.0.0.1:" + strconv.Itoa(s.record.FallbackPort)
	for name, test := range map[string]struct {
		method  string
		headers map[string]string
		allowed bool
	}{
		"navigation from another site": {
			http.MethodGet, map[string]string{headerFetchSite: "cross-site"}, true,
		},
		"client without an origin": {http.MethodPost, nil, true},
		"own page": {
			http.MethodPost, map[string]string{headerOrigin: "http://api.localhost:15080"}, true,
		},
		"sibling port": {
			http.MethodPost, map[string]string{headerOrigin: "http://3000.api.localhost:15080"}, true,
		},
		"own fallback": {http.MethodPost, map[string]string{headerOrigin: fallbackOrigin}, true},
		"browser says same origin": {
			http.MethodPost,
			map[string]string{headerOrigin: "null", headerFetchSite: "same-origin"},
			true,
		},
		"other website": {
			http.MethodPost, map[string]string{headerOrigin: "https://evil.example"}, false,
		},
		"other workspace": {
			http.MethodDelete, map[string]string{headerOrigin: "http://web.localhost:15080"}, false,
		},
		"another local server": {
			http.MethodPut, map[string]string{headerOrigin: "http://localhost:3000"}, false,
		},
		"opaque origin": {http.MethodPost, map[string]string{headerOrigin: "null"}, false},
		"cross site without origin": {
			http.MethodPost, map[string]string{headerFetchSite: "cross-site"}, false,
		},
		"websocket from another website": {
			http.MethodGet,
			map[string]string{headerUpgrade: "websocket", headerOrigin: "http://evil.example"},
			false,
		},
	} {
		request := httptest.NewRequest(test.method, "/", http.NoBody)
		request.Host = testHost
		for key, value := range test.headers {
			request.Header.Set(key, value)
		}
		before, response := forwarded, httptest.NewRecorder()
		s.router.ServeHTTP(response, request)
		s.Equal(test.allowed, forwarded == before+1, name)
		s.Equal(test.allowed, response.Code != http.StatusForbidden, name)
	}
}

func (s *RouterSuite) TestAStuckPortScanDoesNotBlockRemovingTheWorkspace() {
	stuck := &stuckConn{}
	stuck.done = make(chan struct{})
	entry := s.router.endpoints.get(s.record, func(context.Context, Record, Purpose) (Conn, error) {
		return stuck, nil
	})
	scanned := make(chan error, 1)
	go func() {
		_, err := entry.listeningPorts()
		scanned <- err
	}()
	s.Eventually(stuck.scanning.Load, time.Second, time.Millisecond)
	removed := make(chan struct{})
	go func() {
		s.router.endpoints.closeAll()
		close(removed)
	}()
	for _, done := range []func() bool{
		func() bool { <-removed; return true },
		func() bool { return errors.Is(<-scanned, errRemoved) },
	} {
		s.Eventually(done, time.Second, time.Millisecond)
	}
}

func (s *RouterSuite) TestRemovedWorkspaceStopsAnswering() {
	s.get(testHost)
	s.Require().NoError(s.router.registry.Remove("default", "api"))
	s.Equal(http.StatusMisdirectedRequest, s.get(testHost).Code)
}

func (s *RouterSuite) TestFallbackAcceptsLoopbackHostsOnly() {
	port := s.record.FallbackPort
	s.True(loopbackHost("127.0.0.1:"+strconv.Itoa(port), port))
	s.True(loopbackHost("localhost:"+strconv.Itoa(port), port))
	s.False(loopbackHost("evil.example:"+strconv.Itoa(port), port))
}

func (s *RouterSuite) TestAFallbackPortNeverServesAnotherWorkspaceThatTookTheName() {
	ctx := context.Background()
	ports, err := s.router.sync(ctx)
	s.Require().NoError(err)
	port := ports[s.record.Name]
	s.T().Cleanup(func() {
		for _, open := range s.router.fallbacks {
			_ = open.server.Close()
		}
	})
	s.Require().NoError(s.router.registry.Remove("default", "api"))
	replacement, err := s.router.registry.Register(ctx, "work", "api")
	s.Require().NoError(err)
	s.Require().Equal(s.record.Name, replacement.Name)
	response, err := http.Get("http://127.0.0.1:" + strconv.Itoa(port))
	s.Require().NoError(err)
	defer func() { _ = response.Body.Close() }()
	s.Equal(http.StatusMisdirectedRequest, response.StatusCode)
}

func (s *RouterSuite) TestPortLinksOnTheFallbackPointAtTheRouter() {
	s.router.endpoints.get(s.record, func(context.Context, Record, Purpose) (Conn, error) {
		return &twoPortConn{fakeConn{done: make(chan struct{})}}, nil
	})
	request := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	request.Host = "127.0.0.1:" + strconv.Itoa(s.record.FallbackPort)
	response := httptest.NewRecorder()
	s.router.serveWorkspace(response, request, s.record, "")
	s.Contains(response.Body.String(), "http://4000.api.localhost:15080\n")
}

func (s *RouterSuite) connect(_ context.Context, _ Record, purpose Purpose) (Conn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	conn := &fakeConn{address: s.app.Listener.Addr().String(), done: make(chan struct{})}
	s.dials = append(s.dials, purpose)
	if purpose == Heartbeat {
		s.tracked = append(s.tracked, conn)
	}
	return conn, nil
}

func (s *RouterSuite) heartbeat(index int) *fakeConn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tracked[index]
}

func (s *RouterSuite) get(host string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	request.Host = host
	response := httptest.NewRecorder()
	s.router.ServeHTTP(response, request)
	return response
}

func TestActivityHoldLastsUntilTheLingerAfterTheLastRequest(t *testing.T) {
	conn := &fakeConn{done: make(chan struct{})}
	held := &activityHold{
		linger: 20 * time.Millisecond,
		open:   func() (hold, error) { return conn, nil },
	}
	require.NoError(t, held.begin())
	time.Sleep(3 * held.linger)
	require.True(t, alive(conn), "released while a request was open")
	held.end()
	require.True(t, alive(conn), "released without a linger")
	require.Eventually(t, func() bool { return !alive(conn) }, time.Second, time.Millisecond)
}

func TestAnExpiredLingerDoesNotEndALaterOne(t *testing.T) {
	conn := &fakeConn{done: make(chan struct{})}
	held := &activityHold{linger: time.Hour, open: func() (hold, error) { return conn, nil }}
	t.Cleanup(held.close)
	require.NoError(t, held.begin())
	held.end()
	expired := held.period
	require.NoError(t, held.begin())
	held.end()
	held.release(expired)
	require.True(t, alive(conn))
	held.release(held.period)
	require.False(t, alive(conn))
}

func TestAReplacementHoldOpenedAfterTheLastRequestIsStillReleased(t *testing.T) {
	first := &fakeConn{done: make(chan struct{})}
	second := &fakeConn{done: make(chan struct{})}
	replacing, finish := make(chan struct{}), make(chan struct{})
	opened := 0
	held := &activityHold{
		linger: time.Millisecond,
		open: func() (hold, error) {
			opened++
			if opened == 1 {
				return first, nil
			}
			close(replacing)
			<-finish
			return second, nil
		},
	}
	require.NoError(t, held.begin())
	require.NoError(t, first.Close())
	<-replacing
	held.end()
	close(finish)
	require.Eventually(t, func() bool { return !alive(second) }, time.Second, time.Millisecond)
}
