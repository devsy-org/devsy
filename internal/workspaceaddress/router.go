package workspaceaddress

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/devsy-org/devsy/internal/version"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/gofrs/flock"
)

const (
	syncInterval      = time.Second
	readHeaderTimeout = 30 * time.Second
	lockWait          = 15 * time.Second
	lockPoll          = 100 * time.Millisecond

	statusHostName    = "_router." + localhost
	statusTokenHeader = "Devsy-Router-Token" // #nosec G101 -- a header name
)

type fallback struct {
	port   int
	server *http.Server
}

type Router struct {
	registry  Registry
	connect   Connector
	port      int
	version   string
	token     string
	endpoints endpointSet

	mu        sync.Mutex
	stopped   bool
	fallbacks map[string]fallback
}

func NewRouter(registry Registry, connect Connector, port int) *Router {
	return &Router{
		registry:  registry,
		connect:   connect,
		port:      port,
		version:   version.GetVersion(),
		token:     rand.Text(),
		endpoints: endpointSet{entries: map[string]*endpoint{}},
		fallbacks: map[string]fallback{},
	}
}

func (r *Router) Run(ctx context.Context) error {
	if err := os.MkdirAll(r.registry.recordsDir(), 0o700); err != nil {
		return fmt.Errorf("create address directory: %w", err)
	}
	lock := flock.New(filepath.Join(r.registry.dir, routerLockName))
	if owned, err := acquire(ctx, lock); err != nil || !owned {
		return err
	}
	defer func() { _ = lock.Unlock() }()
	statePath := r.registry.statePath()
	_ = os.Remove(statePath)

	listeners, err := listenLoopback(ctx, r.port)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: r, ReadHeaderTimeout: readHeaderTimeout}
	config := r.tlsConfig()
	for _, listener := range listeners {
		sniffing := newSniffListener(listener, config)
		go func() { _ = server.Serve(sniffing) }()
	}
	defer r.shutdown(server)
	state := routerState{Port: r.port, Version: r.version, Token: r.token}
	publish := func() error { return writeJSON(statePath, state) }
	if err := r.registry.locked(publish); err != nil {
		return err
	}
	defer func() {
		if r.ownsState() {
			_ = os.Remove(statePath)
		}
	}()
	return r.watch(ctx)
}

func acquire(ctx context.Context, lock *flock.Flock) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, lockWait)
	defer cancel()
	owned, err := lock.TryLockContext(ctx, lockPoll)
	if ctx.Err() != nil {
		return owned, nil
	}
	return owned, err
}

func listenLoopback(ctx context.Context, port int) ([]net.Listener, error) {
	number := strconv.Itoa(port)
	v4, err := listen(ctx, "tcp4", net.JoinHostPort("127.0.0.1", number))
	if err != nil {
		return nil, fmt.Errorf("listen on port %d: %w", port, err)
	}
	v6, err := listen(ctx, "tcp6", net.JoinHostPort("::1", number))
	switch {
	case err == nil:
		return []net.Listener{v4, v6}, nil
	case errors.Is(err, syscall.EADDRINUSE):
		_ = v4.Close()
		return nil, fmt.Errorf("listen on [::1]:%d: %w", port, err)
	default:
		log.Debugf("no IPv6 loopback: %v", err)
		return []net.Listener{v4}, nil
	}
}

func (r *Router) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	if request.Host == net.JoinHostPort(statusHostName, strconv.Itoa(r.port)) {
		r.serveStatus(w, request)
		return
	}
	name, selector, ok := parseHost(request.Host, r.port)
	if !ok {
		refuse(w)
		return
	}
	record, ok := r.registry.Lookup(name)
	if !ok {
		refuse(w)
		return
	}
	r.serveWorkspace(w, request, record, selector)
}

func (r *Router) serveWorkspace(
	w http.ResponseWriter,
	request *http.Request,
	record Record,
	selector string,
) {
	if forbiddenOrigin(request, record, r.port) {
		http.Error(w, "this request comes from another website", http.StatusForbidden)
		return
	}
	r.endpoints.get(record, r.connect).serve(w, request, selector, r.port)
}

type liveRouter struct {
	Fallbacks map[string]int `json:"fallbacks"`
}

func (r *Router) serveStatus(w http.ResponseWriter, request *http.Request) {
	if request.Header.Get(statusTokenHeader) != r.token {
		refuse(w)
		return
	}
	fallbacks, err := r.sync(context.WithoutCancel(request.Context()))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	status := liveRouter{Fallbacks: fallbacks}
	if err := json.NewEncoder(w).Encode(status); err != nil {
		log.Debugf("report router status: %v", err)
	}
}

func (r *Router) watch(ctx context.Context) error {
	ticker := time.NewTicker(syncInterval)
	defer ticker.Stop()
	for {
		if done, err := r.reconcile(ctx); err != nil || done {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (r *Router) reconcile(ctx context.Context) (done bool, err error) {
	records, err := r.prune()
	if err != nil {
		return false, err
	}
	if _, err := r.sync(ctx); err != nil {
		return false, err
	}
	if len(records) == 0 {
		if done, err = r.retire(); err != nil || done {
			return done, err
		}
	}
	return !r.ownsState(), nil
}

func (r *Router) ownsState() bool {
	var state routerState
	err := readJSON(r.registry.statePath(), &state)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	return err != nil || state.Token == r.token
}

func (r *Router) retire() (bool, error) {
	done := false
	err := r.registry.locked(func() error {
		remaining, err := r.registry.List()
		if err != nil || len(remaining) > 0 {
			return err
		}
		done = true
		return os.Remove(r.registry.statePath())
	})
	return done, err
}

func (r *Router) prune() ([]Record, error) {
	records, err := r.registry.List()
	if err != nil {
		return nil, err
	}
	kept := records[:0]
	for _, record := range records {
		_, err := provider.LoadWorkspaceConfig(record.Context, record.Workspace)
		if errors.Is(err, fs.ErrNotExist) {
			if err := r.registry.Remove(record.Context, record.Workspace); err != nil {
				log.Warnf("%v", err)
			}
			continue
		}
		kept = append(kept, record)
	}
	return kept, nil
}

func (r *Router) sync(ctx context.Context) (map[string]int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	records, err := r.registry.List()
	if err != nil {
		return nil, err
	}
	current := make(map[string]Record, len(records))
	for _, record := range records {
		current[record.Name] = record
	}
	r.endpoints.retain(current)
	return r.syncFallbacks(ctx, current), nil
}

func (r *Router) syncFallbacks(ctx context.Context, current map[string]Record) map[string]int {
	for name, open := range r.fallbacks {
		if current[name].FallbackPort != open.port {
			_ = open.server.Close()
			delete(r.fallbacks, name)
		}
	}
	ports := make(map[string]int, len(current))
	for name, record := range current {
		if _, ok := r.fallbacks[name]; !ok && !r.stopped {
			r.openFallback(ctx, record)
		}
		if open, ok := r.fallbacks[name]; ok {
			ports[name] = open.port
		}
	}
	return ports
}

func (r *Router) openFallback(ctx context.Context, record Record) {
	listener, err := listenFallback(ctx, record.FallbackPort)
	if err != nil {
		if record, err = r.moveFallback(ctx, record); err == nil {
			listener, err = listenFallback(ctx, record.FallbackPort)
		}
	}
	if err != nil {
		log.Warnf("open the fallback port of %s: %v", record.Name, err)
		return
	}
	server := &http.Server{
		ReadHeaderTimeout: readHeaderTimeout,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
			current, ok := r.registry.Lookup(record.Name)
			if !ok || !current.belongsTo(record.Context, record.Workspace) ||
				current.FallbackPort != record.FallbackPort ||
				!loopbackHost(request.Host, record.FallbackPort) {
				refuse(w)
				return
			}
			r.serveWorkspace(w, request, current, "")
		}),
	}
	go func() { _ = server.Serve(listener) }()
	r.fallbacks[record.Name] = fallback{port: record.FallbackPort, server: server}
}

func listenFallback(ctx context.Context, port int) (net.Listener, error) {
	return listen(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
}

func (r *Router) moveFallback(ctx context.Context, record Record) (Record, error) {
	port, err := freeLoopbackPort(ctx)
	if err != nil {
		return record, err
	}
	err = r.registry.locked(func() error {
		current, ok := r.registry.Lookup(record.Name)
		if !ok {
			return errRemoved
		}
		current.FallbackPort = port
		record = current
		return r.registry.save(current)
	})
	return record, err
}

func refuse(w http.ResponseWriter) {
	http.Error(w, "no workspace has this address", http.StatusMisdirectedRequest)
}

func (r *Router) shutdown(server *http.Server) {
	_ = server.Close()
	r.mu.Lock()
	r.stopped = true
	for _, open := range r.fallbacks {
		_ = open.server.Close()
	}
	r.mu.Unlock()
	r.endpoints.closeAll()
}
