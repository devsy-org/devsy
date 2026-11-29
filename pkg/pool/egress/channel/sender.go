package channel

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/egress"
)

const (
	dialWait     = 2 * time.Second
	writeWait    = 2 * time.Second
	retryEvery   = time.Second
	defaultRetry = retryEvery
	ackWait      = time.Second
	maxPending   = 4096
)

// SenderStats counts what a Sender did with decisions.
type SenderStats struct {
	// Sent counts lines written to the socket.
	Sent int
	// Dropped counts decisions not delivered: a failed send, a send while
	// unhealthy, or a decision that cannot be encoded.
	Dropped int
}

// SenderConfig sets a Sender.
type SenderConfig struct {
	// Path is the session socket the pool listens on.
	Path string
	// Retry is the wait between reconnect attempts. Zero means one second.
	Retry  time.Duration
	Logger *slog.Logger
}

// Sender is the sidecar's egress.Recorder. It writes each decision to the
// pool and waits for the recorder's verdict on allows. A transport failure
// makes it unhealthy until Run reconnects. A recorder rejection only refuses
// that tunnel.
type Sender struct {
	cfg SenderConfig

	healthy atomic.Bool
	dialer  func(context.Context) (net.Conn, error)
	stop    context.Context
	stopFn  context.CancelFunc
	writer  chan struct{}

	mu    sync.Mutex
	conn  *senderConn
	stats SenderStats
}

// senderConn's acknowledgement state is guarded by Sender.mu, never by the
// writer slot: a blocked socket write must not delay a reply or interruption.
type senderConn struct {
	net.Conn
	done    chan struct{}
	pending map[uint64]chan bool
	sent    uint64
	replied uint64
	readEOF bool
}

var _ egress.Recorder = (*Sender)(nil)

// NewSender checks the config. The Sender is not healthy until Run has
// connected.
func NewSender(cfg SenderConfig) (*Sender, error) {
	if cfg.Path == "" {
		return nil, errors.New("egress channel sender needs a socket path")
	}
	if cfg.Retry < 0 {
		return nil, errors.New("egress channel retry must not be negative")
	}
	if cfg.Retry == 0 {
		cfg.Retry = defaultRetry
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	s := &Sender{cfg: cfg, writer: make(chan struct{}, 1)}
	s.stop, s.stopFn = context.WithCancel(context.Background())
	return s, nil
}

// Interrupt makes every send, dial and write that is waiting on the pool
// return at once, and every later send fail. The proxy calls it when a stop
// has waited long enough for decisions in flight, so a pool that stopped
// answering cannot hold the shutdown. It is safe to call more than once.
func (s *Sender) Interrupt() {
	s.stopFn()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeLocked()
}

// Healthy reports whether decisions are reaching the pool.
func (s *Sender) Healthy() bool { return s.healthy.Load() }

// Stats returns a copy of the counters.
func (s *Sender) Stats() SenderStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// Denied sends a refusal without waiting for a reply.
func (s *Sender) Denied(d egress.Denial) {
	raw, err := EncodeDenial(d)
	if err != nil || !s.takeWriter(s.stop) {
		s.drop(kindDeny, err)
		return
	}
	defer s.releaseWriter()
	conn := s.current()
	if conn == nil {
		s.drop(kindDeny, nil)
		return
	}
	if err := s.writeDenial(conn, raw); err != nil {
		s.sendFailed(kindDeny, err)
		return
	}
	s.countSent()
}

// Allowed returns true only after the pool accepts the decision.
func (s *Sender) Allowed(a egress.Allow) bool {
	conn := s.current()
	if conn == nil {
		s.drop(kindAllow, nil)
		return false
	}
	ctx, cancel := context.WithTimeout(s.stop, ackWait)
	defer cancel()
	if !s.takeWriter(ctx) {
		s.fail(conn)
		s.drop(kindAllow, nil)
		return false
	}
	reply := s.sendAllow(ctx, conn, a)
	s.releaseWriter()
	return reply != nil && s.waitAck(ctx, conn, reply)
}

// Run connects, sends the ready line, and reconnects whenever the Sender is
// unhealthy, until ctx ends. It closes the connection on return.
func (s *Sender) Run(ctx context.Context) error {
	defer s.Interrupt()
	stop := context.AfterFunc(ctx, s.Interrupt)
	defer stop()
	for ctx.Err() == nil {
		if !s.Healthy() {
			s.reconnect(ctx)
		}
		select {
		case <-ctx.Done():
		case <-s.stop.Done():
			return nil
		case <-time.After(s.cfg.Retry):
		}
	}
	return nil
}

func (s *Sender) writeDenial(conn *senderConn, raw []byte) error {
	if err := writeLine(conn, raw, time.Now().Add(writeWait)); err == nil {
		return nil
	}
	s.fail(conn)
	// Denials retain the retry on a stale connection. An allow is never
	// resent because the recorder may have counted it before the write failed.
	conn, err := s.connect(s.stop)
	if err != nil {
		return err
	}
	if err = writeLine(conn, raw, time.Now().Add(writeWait)); err != nil {
		s.fail(conn)
	}
	return err
}

func (s *Sender) sendAllow(ctx context.Context, conn *senderConn, a egress.Allow) <-chan bool {
	seq := conn.sent + 1
	raw, err := EncodeAllow(a, seq)
	if err != nil {
		s.drop(kindAllow, err)
		return nil
	}
	reply := s.queue(conn, seq)
	if reply == nil {
		s.drop(kindAllow, nil)
		return nil
	}
	deadline, _ := ctx.Deadline()
	if err := writeLine(conn, raw, deadline); err != nil {
		s.fail(conn)
		s.sendFailed(kindAllow, err)
		return nil
	}
	s.countSent()
	return reply
}

func (s *Sender) queue(conn *senderConn, seq uint64) <-chan bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != conn || len(conn.pending) >= maxPending {
		return nil
	}
	if conn.readEOF {
		s.closeLocked()
		return nil
	}
	reply := make(chan bool, 1)
	conn.sent = seq
	conn.pending[seq] = reply
	return reply
}

func (s *Sender) waitAck(ctx context.Context, conn *senderConn, reply <-chan bool) bool {
	select {
	case accepted := <-reply:
		deadline, _ := ctx.Deadline()
		if time.Now().Before(deadline) && ctx.Err() == nil && s.current() == conn {
			return accepted
		}
	case <-conn.done:
	case <-ctx.Done():
	}
	s.fail(conn)
	s.bumpDropped()
	return false
}

func (s *Sender) reconnect(ctx context.Context) {
	if !s.takeWriter(ctx) {
		return
	}
	defer s.releaseWriter()
	if s.Healthy() {
		return
	}
	if _, err := s.connect(ctx); err != nil {
		s.cfg.Logger.Warn("egress channel reconnect failed")
	}
}

func (s *Sender) connect(ctx context.Context) (*senderConn, error) {
	raw, err := s.dial(ctx)
	if err != nil {
		return nil, err
	}
	conn := &senderConn{Conn: raw, done: make(chan struct{}), pending: make(map[uint64]chan bool)}
	if !s.install(conn) {
		_ = conn.Close()
		return nil, net.ErrClosed
	}
	if err := writeLine(conn, encodeReady(), time.Now().Add(writeWait)); err != nil {
		s.fail(conn)
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != conn || s.stop.Err() != nil {
		return nil, net.ErrClosed
	}
	s.healthy.Store(true)
	go s.readAcks(conn)
	return conn, nil
}

func (s *Sender) install(conn *senderConn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop.Err() != nil {
		return false
	}
	s.closeLocked()
	s.conn = conn
	return true
}

func (s *Sender) dial(ctx context.Context) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialWait)
	defer cancel()
	if s.dialer != nil {
		return s.dialer(ctx)
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", s.cfg.Path)
}

func (s *Sender) takeWriter(ctx context.Context) bool {
	select {
	case s.writer <- struct{}{}:
		if ctx.Err() == nil && s.stop.Err() == nil {
			return true
		}
		s.releaseWriter()
	case <-ctx.Done():
	case <-s.stop.Done():
	}
	return false
}

func (s *Sender) releaseWriter() { <-s.writer }

func (s *Sender) current() *senderConn {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.healthy.Load() && s.stop.Err() == nil {
		return s.conn
	}
	return nil
}

func (s *Sender) readAcks(conn *senderConn) {
	r := bufio.NewReaderSize(conn, MaxLine)
	for {
		raw, err := r.ReadSlice('\n')
		if err != nil {
			if len(raw) == 0 && errors.Is(err, io.EOF) {
				s.readEOF(conn)
			} else {
				s.fail(conn)
			}
			return
		}
		ev, err := Decode(raw)
		if err != nil || !s.deliverAck(conn, ev) {
			s.fail(conn)
			return
		}
	}
}

func (s *Sender) deliverAck(conn *senderConn, ev Event) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != conn || ev.Kind != KindAck || ev.Seq != conn.replied+1 {
		return false
	}
	reply, ok := conn.pending[ev.Seq]
	if !ok {
		return false
	}
	delete(conn.pending, ev.Seq)
	conn.replied = ev.Seq
	reply <- ev.Accepted
	return true
}

func (s *Sender) readEOF(conn *senderConn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	conn.readEOF = true
	// Keep an idle socket around for the denial path's stale-write retry.
	if s.conn == conn && len(conn.pending) != 0 {
		s.closeLocked()
	}
}

func (s *Sender) fail(conn *senderConn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == conn {
		s.closeLocked()
	}
}

func (s *Sender) closeLocked() {
	s.healthy.Store(false)
	if s.conn != nil {
		_ = s.conn.Close()
		clear(s.conn.pending)
		close(s.conn.done)
		s.conn = nil
	}
}

func (s *Sender) countSent() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stats.Sent++
}

func (s *Sender) bumpDropped() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stats.Dropped++
}

func (s *Sender) sendFailed(kind string, err error) {
	s.bumpDropped()
	s.cfg.Logger.Warn("egress channel send failed", "decision", kind, "error", err.Error())
}

func (s *Sender) drop(kind string, encodeErr error) {
	s.bumpDropped()
	reason := "channel unavailable"
	switch {
	case encodeErr != nil:
		reason = "cannot encode"
	case s.stop.Err() != nil:
		reason = "channel interrupted"
	case !s.Healthy():
		reason = "channel unhealthy"
	}
	s.cfg.Logger.Warn("egress decision dropped", "decision", kind, "reason", reason)
}
