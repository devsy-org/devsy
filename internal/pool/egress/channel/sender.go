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

	"github.com/devsy-org/devsy/internal/pool/egress"
)

const (
	dialWait     = 2 * time.Second
	writeWait    = 2 * time.Second
	retryEvery   = time.Second
	defaultRetry = retryEvery
	ackWait      = time.Second
	denySlotWait = time.Second
	maxPending   = 4096

	connectFailed     = "connect_failed"
	writeFailed       = "write_failed"
	ackTimeout        = "ack_timeout"
	ackConnectionLost = "ack_connection_lost"
	ackProtocol       = "ack_protocol"
	writerWaitTimeout = "writer_wait_timeout"
)

// SenderStats counts what a Sender did with decisions.
type SenderStats struct {
	// Sent counts lines written to the socket.
	Sent int
	// Dropped counts decisions that time out waiting for the writer, cannot
	// be encoded, or fail during a send (including a failed redial).
	Dropped int
	// Rejected counts explicit refusals from the pool recorder.
	Rejected int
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
// makes it unhealthy until Run or a decision reconnects. A decision that finds
// it unhealthy dials once itself before it is dropped, so a send between a
// failure and Run's next retry is not lost. A recorder rejection only refuses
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
	badAck  bool
}

var _ egress.Recorder = (*Sender)(nil)

// NewSender checks the config. The Sender is not healthy until Run or a
// decision has connected.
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

// Healthy reports whether a connection to the pool is installed. Decisions
// still wait behind the ready handshake on that connection.
func (s *Sender) Healthy() bool { return s.healthy.Load() }

// Stats returns a copy of the counters.
func (s *Sender) Stats() SenderStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// Denied waits up to one second for the writer, then sends a refusal without
// waiting for a reply.
func (s *Sender) Denied(d egress.Denial) {
	raw, err := EncodeDenial(d)
	if err != nil {
		s.drop(kindDeny, err)
		return
	}
	ctx, cancel := context.WithTimeout(s.stop, denySlotWait)
	acquired := s.takeDenialWriter(ctx)
	cancel()
	if !acquired {
		return
	}
	defer s.releaseWriter()
	conn, fresh := s.connection(s.stop)
	if conn == nil {
		s.drop(kindDeny, nil)
		return
	}
	if reason := s.sendDenial(conn, raw, fresh); reason != "" {
		s.sendFailed(kindDeny, reason)
		return
	}
	s.countSent()
}

// Allowed returns true only after the pool accepts the decision.
// A failed or timed-out ack can leave an audit allow for a tunnel that carried no traffic.
func (s *Sender) Allowed(a egress.Allow) bool {
	ctx, cancel := context.WithTimeout(s.stop, ackWait)
	defer cancel()
	if !s.takeDecisionWriter(ctx, kindAllow) {
		return false
	}
	conn, fresh := s.connection(ctx)
	if conn == nil {
		s.releaseWriter()
		s.drop(kindAllow, nil)
		return false
	}
	conn, reply := s.sendAllow(ctx, conn, a, fresh)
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

// connection returns the installed connection. With none it dials and sends
// the ready line once, within dialWait in all, and reports the connection as
// fresh so the caller does not replace it a second time. The caller holds the
// writer slot, which is also what Run takes to reconnect, so the two never dial
// at once.
func (s *Sender) connection(ctx context.Context) (conn *senderConn, fresh bool) {
	if conn = s.current(); conn != nil {
		return conn, false
	}
	ctx, cancel := context.WithTimeout(ctx, dialWait)
	defer cancel()
	conn, err := s.connect(ctx)
	if err != nil {
		s.cfg.Logger.Warn("egress channel reconnect failed")
		return nil, false
	}
	return conn, true
}

func (s *Sender) sendDenial(conn *senderConn, raw []byte, fresh bool) string {
	if !fresh {
		return s.writeDenial(conn, raw)
	}
	if err := writeLine(conn, raw, time.Now().Add(writeWait)); err != nil {
		s.fail(conn)
		return writeFailed
	}
	return ""
}

func (s *Sender) writeDenial(conn *senderConn, raw []byte) string {
	if err := writeLine(conn, raw, time.Now().Add(writeWait)); err == nil {
		return ""
	}
	s.fail(conn)
	conn, err := s.connect(s.stop)
	if err != nil {
		return connectFailed
	}
	if err := writeLine(conn, raw, time.Now().Add(writeWait)); err != nil {
		s.fail(conn)
		return writeFailed
	}
	return ""
}

type allowWrite struct {
	raw   []byte
	reply <-chan bool
}

func (s *Sender) sendAllow(
	ctx context.Context,
	conn *senderConn,
	a egress.Allow,
	fresh bool,
) (*senderConn, <-chan bool) {
	write, stale := s.prepareAllow(conn, a)
	if stale {
		conn, write = s.replaceForAllow(ctx, a, fresh)
		if conn == nil {
			return nil, nil
		}
	}
	if write.reply == nil {
		return nil, nil
	}
	deadline, _ := ctx.Deadline()
	// A failed write can already have reached the recorder. Never resend it.
	if err := writeLine(conn, write.raw, deadline); err != nil {
		s.fail(conn)
		s.sendFailed(kindAllow, writeFailed)
		return nil, nil
	}
	s.countSent()
	return conn, write.reply
}

func (s *Sender) replaceForAllow(
	ctx context.Context,
	a egress.Allow,
	fresh bool,
) (*senderConn, allowWrite) {
	if fresh {
		s.sendFailed(kindAllow, ackConnectionLost)
		return nil, allowWrite{}
	}
	conn, err := s.connect(ctx)
	if err != nil {
		s.sendFailed(kindAllow, connectFailed)
		return nil, allowWrite{}
	}
	write, stale := s.prepareAllow(conn, a)
	if stale {
		s.sendFailed(kindAllow, ackConnectionLost)
		return nil, allowWrite{}
	}
	return conn, write
}

func (s *Sender) prepareAllow(conn *senderConn, a egress.Allow) (allowWrite, bool) {
	seq := conn.sent + 1
	raw, err := EncodeAllow(a, seq)
	if err != nil {
		s.drop(kindAllow, err)
		return allowWrite{}, false
	}
	reply, stale := s.queue(conn, seq)
	if reply == nil && !stale {
		s.drop(kindAllow, nil)
	}
	return allowWrite{raw: raw, reply: reply}, stale
}

func (s *Sender) queue(conn *senderConn, seq uint64) (<-chan bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != conn || len(conn.pending) >= maxPending {
		return nil, false
	}
	if conn.readEOF {
		s.closeLocked()
		return nil, true
	}
	reply := make(chan bool, 1)
	conn.sent = seq
	conn.pending[seq] = reply
	return reply, false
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
	s.sendFailed(kindAllow, ackFailure(ctx, conn))
	return false
}

func ackFailure(ctx context.Context, conn *senderConn) string {
	select {
	case <-conn.done:
		if conn.badAck {
			return ackProtocol
		}
	default:
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return ackTimeout
	}
	return ackConnectionLost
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
	if !s.install(ctx, conn) {
		_ = conn.Close()
		return nil, net.ErrClosed
	}
	// The writer slot keeps decisions behind the handshake even though the
	// proxy can now see that the connected sender is healthy.
	ready := append([]byte(readyVersionLine), encodeReady(s.Healthy())...)
	if err := writeLine(conn, ready, readyDeadline(ctx)); err != nil {
		s.fail(conn)
		return nil, err
	}
	if s.current() != conn || ctx.Err() != nil {
		s.fail(conn)
		return nil, net.ErrClosed
	}
	go s.readAcks(conn)
	return conn, nil
}

func readyDeadline(ctx context.Context) time.Time {
	deadline := time.Now().Add(writeWait)
	if limit, ok := ctx.Deadline(); ok && limit.Before(deadline) {
		return limit
	}
	return deadline
}

func (s *Sender) install(ctx context.Context, conn *senderConn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || s.stop.Err() != nil {
		return false
	}
	s.closeLocked()
	s.conn = conn
	s.healthy.Store(true)
	return true
}

func (s *Sender) dial(ctx context.Context) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialWait)
	defer cancel()
	if s.stop.Err() != nil || ctx.Err() != nil {
		return nil, net.ErrClosed
	}
	if s.dialer != nil {
		return s.dialer(ctx)
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", s.cfg.Path)
}

func (s *Sender) takeDenialWriter(ctx context.Context) bool {
	if !s.takeDecisionWriter(ctx, kindDeny) {
		return false
	}
	// The deadline can pass before the timer delivers cancellation.
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		s.releaseWriter()
		s.sendFailed(kindDeny, writerWaitTimeout)
		return false
	}
	return true
}

func (s *Sender) takeDecisionWriter(ctx context.Context, kind string) bool {
	if s.takeWriter(ctx) {
		return true
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		s.sendFailed(kind, writerWaitTimeout)
	} else {
		s.drop(kind, nil)
	}
	return false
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
			s.readFailed(conn, raw, err)
			return
		}
		ev, err := Decode(raw)
		if err != nil || !s.deliverAck(conn, ev) {
			s.failProtocol(conn)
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
	if !ev.Accepted {
		s.stats.Rejected++
	}
	reply <- ev.Accepted
	return true
}

func (s *Sender) readFailed(conn *senderConn, raw []byte, err error) {
	switch {
	case errors.Is(err, bufio.ErrBufferFull), len(raw) != 0:
		s.failProtocol(conn)
	case errors.Is(err, io.EOF):
		s.readEOF(conn)
	default:
		s.fail(conn)
	}
}

func (s *Sender) failProtocol(conn *senderConn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == conn {
		conn.badAck = true
		s.closeLocked()
	}
}

func (s *Sender) readEOF(conn *senderConn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	conn.readEOF = true
	// A normal idle close can be recovered before the next decision.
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

func (s *Sender) sendFailed(kind, reason string) {
	s.bumpDropped()
	s.cfg.Logger.Warn("egress channel send failed", "decision", kind, "reason", reason)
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
