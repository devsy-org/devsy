package channel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"os"
	"slices"
	"sync"
	"time"
)

var (
	errSessionNotOpen = errors.New("egress session channel is not open")
	errChannelStopped = errors.New("egress session channel stopped")
)

// Hub keeps one live event channel per session.
type Hub struct {
	logger *slog.Logger
	mu     sync.Mutex
	open   map[string]*Channel
	closed bool
}

// Channel serves one session's events until Close.
type Channel struct {
	hub          *Hub
	session      string
	path         string
	file         os.FileInfo
	unlinkSocket func(string) error
	server       *Server
	cancel       context.CancelFunc
	closing      chan struct{}
	done         chan struct{}
	serveErr     error
	onClosed     func()
	once         sync.Once
	closeErr     error
}

// NewHub returns a registry for event channels. A nil logger discards.
func NewHub(logger *slog.Logger) *Hub {
	return &Hub{logger: logger, open: make(map[string]*Channel)}
}

type openOptions struct{ onClosed func() }

// OpenOption configures a channel opened by a Hub.
type OpenOption func(*openOptions)

// WithOnClosed sets a hook called once at the end of Close, after unregistering
// the channel and cleaning up the socket. It is not called if Open fails.
func WithOnClosed(hook func()) OpenOption {
	return func(o *openOptions) { o.onClosed = hook }
}

// Open starts the event server at socketPath, inside a private directory
// managed by the caller. The session is only used as a registry key.
// Open before Spawn and Start. If a caller holds a socket lease, use
// WithOnClosed to release it after cleanup. Close after Reclaim, so no sidecar
// is left sending to a stopped server. A sink that implements io.Closer is
// closed after the server drains.
func (h *Hub) Open(session, socketPath string, sink Sink, options ...OpenOption) (*Channel, error) {
	if session == "" {
		return nil, errors.New("egress session is empty")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, errChannelStopped
	}
	if h.open[session] != nil {
		return nil, errors.New("egress session channel is already open")
	}
	server, err := NewServer(sink, h.logger)
	if err != nil {
		return nil, err
	}
	listener, err := Listen(socketPath)
	if err != nil {
		return nil, err
	}
	file, err := os.Lstat(socketPath)
	if err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("stat egress channel socket: %w", err)
	}
	// The listener must not unlink a replacement socket.
	listener.(*net.UnixListener).SetUnlinkOnClose(false)
	var opts openOptions
	for _, option := range options {
		option(&opts)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch := &Channel{
		hub:          h,
		session:      session,
		path:         socketPath,
		file:         file,
		unlinkSocket: os.Remove,
		server:       server,
		cancel:       cancel,
		closing:      make(chan struct{}),
		done:         make(chan struct{}),
		onClosed:     opts.onClosed,
	}
	h.open[session] = ch
	go ch.serve(ctx, listener)
	return ch, nil
}

// Close stops remaining event servers and prevents new ones from opening.
func (h *Hub) Close() error {
	h.Seal()
	h.mu.Lock()
	channels := slices.Collect(maps.Values(h.open))
	h.mu.Unlock()

	var errs []error
	for _, ch := range channels {
		errs = append(errs, ch.Close())
	}
	return errors.Join(errs...)
}

// CloseSession closes the channel registered for session if it serves sink, so
// a caller rolling back a failed Open never closes another caller's channel.
// The sink must be comparable, such as a pointer.
func (h *Hub) CloseSession(session string, sink Sink) error {
	h.mu.Lock()
	ch := h.open[session]
	h.mu.Unlock()
	if ch == nil || ch.server.sink != sink {
		return nil
	}
	return ch.Close()
}

// Seal prevents new event channels without disturbing existing ones.
func (h *Hub) Seal() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
}

// Wait reports when the registered session receives a compatible, healthy ready.
// It returns ErrProtocolMismatch at once if the sidecar names another version.
func (h *Hub) Wait(ctx context.Context, session string) error {
	h.mu.Lock()
	ch := h.open[session]
	h.mu.Unlock()
	if ch == nil {
		return errSessionNotOpen
	}
	return ch.wait(ctx)
}

// Socket returns the path to pass as the provider's events socket.
func (c *Channel) Socket() string { return c.path }

// Stats returns a copy of the server's counters.
func (c *Channel) Stats() ServerStats { return c.server.Stats() }

// Close unregisters the channel, stops its server, and removes its socket.
// It leaves the caller's directory and runs the close hook last, so the caller
// can release its lease. Close after Reclaim: decisions the sidecar sends
// while the server is stopped are lost, because denies are not acknowledged.
func (c *Channel) Close() error {
	c.once.Do(func() {
		c.hub.mu.Lock()
		delete(c.hub.open, c.session)
		close(c.closing)
		c.hub.mu.Unlock()
		if c.onClosed != nil {
			defer c.onClosed()
		}
		defer func() {
			c.hub.mu.Lock()
			defer c.hub.mu.Unlock()
			if c.removeSocket() != nil {
				c.closeErr = errors.Join(c.closeErr, c.removeSocket())
			}
		}()
		c.cancel()
		c.closeErr = c.waitForServe()
		if sink, ok := c.server.sink.(io.Closer); ok {
			c.closeErr = errors.Join(c.closeErr, sink.Close())
		}
	})
	return c.closeErr
}

func (c *Channel) serve(ctx context.Context, listener net.Listener) {
	c.serveErr = c.server.Serve(ctx, listener)
	close(c.done)
}

func (c *Channel) wait(ctx context.Context) error {
	select {
	case <-c.closing:
		return errChannelStopped
	case <-c.done:
		return errChannelStopped
	case <-ctx.Done():
	case <-c.server.Ready():
		if c.stopped() {
			return errChannelStopped
		}
	case <-c.server.Mismatch():
		if err := c.mismatchResult(); err != nil {
			return err
		}
	}
	return contextResult(ctx)
}

func contextResult(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("wait for egress readiness: %w", err)
	}
	return nil
}

// mismatchResult fails the wait unless a compatible sidecar has since become
// ready, which a rolling replacement can do.
func (c *Channel) mismatchResult() error {
	if c.stopped() {
		return errChannelStopped
	}
	select {
	case <-c.server.Ready():
		return nil
	default:
		return c.server.mismatchError()
	}
}

func (c *Channel) stopped() bool {
	select {
	case <-c.closing:
		return true
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *Channel) waitForServe() error {
	timer := time.NewTimer(3 * drainWait)
	defer timer.Stop()
	select {
	case <-c.done:
		return c.serveErr
	case <-timer.C:
		return errors.New("egress session channel did not stop after draining")
	}
}

func (c *Channel) removeSocket() error {
	info, err := os.Lstat(c.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("stat egress channel socket: %w", err)
	case !os.SameFile(info, c.file):
		return nil
	}
	if err := c.unlinkSocket(c.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove egress channel socket: %w", err)
	}
	return nil
}
