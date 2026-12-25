package resume

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

const (
	frameHello byte = 'H'
	frameData  byte = 'D'
	frameAck   byte = 'A'
	framePing  byte = 'P'
	framePong  byte = 'O'
	frameClose byte = 'C'

	headerSize   = 9
	maxFrameData = 32 * 1024

	DefaultSendBuffer    = 4 * 1024 * 1024
	DefaultReceiveBuffer = 1024 * 1024
	DefaultPingInterval  = 5 * time.Second
	DefaultSilenceLimit  = 20 * time.Second

	closeWait = 2 * time.Second
)

var (
	ErrTransportLost = errors.New("resume: transport lost")
	ErrOutOfSync     = errors.New("resume: peer asked for data that is no longer kept")
	ErrClosed        = errors.New("resume: stream closed")
)

type Options struct {
	SendBuffer    int
	ReceiveBuffer int
	PingInterval  time.Duration
	SilenceLimit  time.Duration
	OnResume      func(count uint64)
}

func (o Options) withDefaults() Options {
	if o.SendBuffer <= 0 {
		o.SendBuffer = DefaultSendBuffer
	}
	if o.ReceiveBuffer <= 0 {
		o.ReceiveBuffer = DefaultReceiveBuffer
	}
	if o.SilenceLimit <= 0 {
		o.SilenceLimit = DefaultSilenceLimit
	}
	return o
}

type Stream struct {
	opts Options

	mu   sync.Mutex
	cond *sync.Cond

	out     []byte
	outBase uint64
	sent    uint64

	in       []byte
	received uint64

	needAck  bool
	needPong bool
	lastPing time.Time
	lastSeen time.Time

	localClosed  bool
	closeSent    bool
	remoteClosed bool
	failed       error

	transport  io.ReadWriteCloser
	generation uint64
	broken     uint64
	detached   chan struct{}
	attachedAt time.Time
	resumes    uint64

	closeSentAt    time.Time
	remoteClosedAt time.Time
	detachedAt     time.Time
}

func NewStream(opts Options) *Stream {
	s := &Stream{opts: opts.withDefaults(), detachedAt: time.Now()}
	s.cond = sync.NewCond(&s.mu)
	return s
}

func (s *Stream) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.in) == 0 {
		if s.remoteClosed {
			return 0, io.EOF
		}
		if s.failed != nil {
			return 0, s.failed
		}
		if s.localClosed {
			return 0, ErrClosed
		}
		s.cond.Wait()
	}
	n := copy(p, s.in)
	s.in = s.in[n:]
	if len(s.in) == 0 {
		s.in = nil
	}
	s.cond.Broadcast()
	return n, nil
}

func (s *Stream) Write(p []byte) (int, error) {
	written := 0
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(p) > 0 {
		if s.localClosed || s.remoteClosed {
			return written, ErrClosed
		}
		if s.failed != nil {
			return written, s.failed
		}
		room := s.opts.SendBuffer - len(s.out)
		if room <= 0 {
			s.cond.Wait()
			continue
		}
		n := min(room, len(p))
		s.out = append(s.out, p[:n]...)
		p = p[n:]
		written += n
		s.cond.Broadcast()
	}
	return written, nil
}

func (s *Stream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.localClosed = true
	s.cond.Broadcast()
	return nil
}

func (s *Stream) Fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed == nil {
		s.failed = err
	}
	if s.transport != nil {
		_ = s.transport.Close()
	}
	s.cond.Broadcast()
}

func (s *Stream) Finished() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finishedLocked()
}

func (s *Stream) RemoteClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remoteClosed
}

func (s *Stream) DetachedFor() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transport != nil {
		return 0
	}
	return time.Since(s.detachedAt)
}

func (s *Stream) Resumes() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resumes
}

func (s *Stream) Attach(transport io.ReadWriteCloser) error {
	detached := make(chan struct{})
	generation, err := s.takeOver(transport, detached)
	if err != nil {
		_ = transport.Close()
		return err
	}
	defer func() {
		_ = transport.Close()
		s.mu.Lock()
		if s.generation == generation {
			s.transport = nil
			s.detachedAt = time.Now()
		}
		s.cond.Broadcast()
		s.mu.Unlock()
		close(detached)
	}()

	if err := s.handshake(transport, generation); err != nil {
		return err
	}

	stop := make(chan struct{})
	readErr := make(chan error, 1)
	go func() {
		err := s.readLoop(transport, generation)
		s.mu.Lock()
		if err != nil {
			s.broken = generation
		}
		s.cond.Broadcast()
		s.mu.Unlock()
		readErr <- err
	}()
	go s.watch(transport, generation, stop)
	writeErr := s.writeLoop(transport, generation)
	close(stop)
	_ = transport.Close()
	s.mu.Lock()
	s.broken = generation
	s.cond.Broadcast()
	s.mu.Unlock()
	rerr := <-readErr

	if s.Finished() {
		s.mu.Lock()
		failed := s.failed
		s.mu.Unlock()
		return failed
	}
	return fmt.Errorf("%w: %w", ErrTransportLost, errors.Join(writeErr, rerr))
}

func (s *Stream) handshake(transport io.ReadWriteCloser, generation uint64) error {
	stuck := time.AfterFunc(s.opts.SilenceLimit, func() { _ = transport.Close() })
	defer stuck.Stop()
	s.mu.Lock()
	received := s.received
	s.mu.Unlock()

	helloErr := make(chan error, 1)
	go func() { helloErr <- writeFrame(transport, frameHello, received, nil) }()
	kind, peerReceived, err := readHeader(transport)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrTransportLost, err)
	}
	if err := <-helloErr; err != nil {
		return fmt.Errorf("%w: %w", ErrTransportLost, err)
	}
	if kind != frameHello {
		return fmt.Errorf("%w: unexpected first frame %q", ErrTransportLost, kind)
	}
	count, err := s.resumeFrom(generation, peerReceived)
	if err != nil {
		if !errors.Is(err, ErrTransportLost) {
			s.Fail(err)
		}
		return err
	}
	if s.opts.OnResume != nil {
		s.opts.OnResume(count)
	}
	return nil
}

func (s *Stream) takeOver(transport io.ReadWriteCloser, detached chan struct{}) (uint64, error) {
	for {
		s.mu.Lock()
		if s.finishedLocked() {
			s.mu.Unlock()
			return 0, ErrClosed
		}
		if s.transport == nil {
			s.generation++
			s.transport = transport
			s.detached = detached
			s.attachedAt = time.Now()
			s.lastSeen = time.Now()
			s.lastPing = time.Now()
			generation := s.generation
			s.mu.Unlock()
			return generation, nil
		}
		previous := s.transport
		wait := s.detached
		s.generation++
		s.transport = nil
		s.cond.Broadcast()
		s.mu.Unlock()
		_ = previous.Close()
		if wait != nil {
			<-wait
		}
	}
}

func (s *Stream) resumeFrom(generation, peerReceived uint64) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.generation != generation {
		return 0, fmt.Errorf("%w: a newer connection took over", ErrTransportLost)
	}
	end := s.outBase + uint64(len(s.out))
	if peerReceived < s.outBase || peerReceived > end {
		return 0, fmt.Errorf(
			"%w (kept %d to %d, asked %d)", ErrOutOfSync, s.outBase, end, peerReceived,
		)
	}
	s.out = s.out[peerReceived-s.outBase:]
	s.outBase = peerReceived
	s.sent = peerReceived
	s.needAck = false
	s.needPong = false
	s.closeSent = false
	s.resumes++
	s.cond.Broadcast()
	return s.resumes, nil
}

type pendingWrite struct {
	kind  byte
	value uint64
	data  []byte
	close bool
}

func (s *Stream) nextWrite(generation uint64) (pendingWrite, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		if s.generation != generation || s.broken == generation || s.failed != nil {
			return pendingWrite{}, false
		}
		if next, ok := s.nextFrameLocked(); ok {
			return next, true
		}
		if s.closingDoneLocked() {
			return pendingWrite{}, false
		}
		s.cond.Wait()
	}
}

func (s *Stream) nextFrameLocked() (pendingWrite, bool) {
	if control, ok := s.nextControlLocked(); ok {
		return control, true
	}
	if data, ok := s.nextDataLocked(); ok {
		return data, true
	}
	if s.localClosed && !s.closeSent {
		return pendingWrite{kind: frameClose, close: true}, true
	}
	return pendingWrite{}, false
}

func (s *Stream) nextControlLocked() (pendingWrite, bool) {
	if s.needPong {
		s.needPong = false
		return pendingWrite{kind: framePong}, true
	}
	if s.needAck {
		s.needAck = false
		return pendingWrite{kind: frameAck, value: s.received}, true
	}
	if s.opts.PingInterval > 0 && time.Since(s.lastPing) >= s.opts.PingInterval {
		s.lastPing = time.Now()
		return pendingWrite{kind: framePing}, true
	}
	return pendingWrite{}, false
}

func (s *Stream) nextDataLocked() (pendingWrite, bool) {
	end := s.outBase + uint64(len(s.out))
	if s.remoteClosed || s.sent >= end {
		return pendingWrite{}, false
	}
	start := s.sent - s.outBase
	n := min(uint64(maxFrameData), end-s.sent)
	data := make([]byte, n)
	copy(data, s.out[start:start+n])
	s.sent += n
	return pendingWrite{kind: frameData, value: n, data: data}, true
}

func (s *Stream) closingDoneLocked() bool {
	switch {
	case s.closeSent && s.remoteClosed:
		return true
	case s.closeSent:
		return time.Since(s.closeSentAt) > closeWait
	case s.remoteClosed:
		return time.Since(s.remoteClosedAt) > closeWait
	}
	return false
}

func (s *Stream) writeLoop(transport io.Writer, generation uint64) error {
	for {
		next, ok := s.nextWrite(generation)
		if !ok {
			return nil
		}
		if err := writeFrame(transport, next.kind, next.value, next.data); err != nil {
			return err
		}
		if next.close {
			s.mu.Lock()
			if s.generation == generation {
				s.closeSent = true
				s.closeSentAt = time.Now()
			}
			s.cond.Broadcast()
			s.mu.Unlock()
		}
	}
}

func (s *Stream) readLoop(transport io.Reader, generation uint64) error {
	buf := make([]byte, maxFrameData)
	for {
		kind, value, err := readHeader(transport)
		if err != nil {
			return err
		}
		var data []byte
		if kind == frameData {
			if value > maxFrameData {
				return fmt.Errorf("frame of %d bytes is too large", value)
			}
			data = buf[:value]
			if _, err := io.ReadFull(transport, data); err != nil {
				return err
			}
		}
		if done, err := s.accept(generation, kind, value, data); done {
			return err
		}
	}
}

func (s *Stream) accept(generation uint64, kind byte, value uint64, data []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.generation != generation {
		return true, nil
	}
	s.lastSeen = time.Now()
	done, err := s.acceptLocked(generation, kind, value, data)
	s.cond.Broadcast()
	return done, err
}

func (s *Stream) acceptLocked(
	generation uint64,
	kind byte,
	value uint64,
	data []byte,
) (bool, error) {
	switch kind {
	case frameData:
		return !s.acceptDataLocked(generation, data), nil
	case frameAck:
		err := s.acceptAckLocked(value)
		return err != nil, err
	case framePing, framePong:
		s.needPong = s.needPong || kind == framePing
		return false, nil
	case frameClose:
		s.remoteClosed = true
		s.remoteClosedAt = time.Now()
		return true, nil
	}
	return true, fmt.Errorf("unknown frame %q", kind)
}

func (s *Stream) acceptDataLocked(generation uint64, data []byte) bool {
	for len(s.in) >= s.opts.ReceiveBuffer && s.attachmentAliveLocked(generation) && !s.localClosed {
		s.cond.Wait()
	}
	if !s.attachmentAliveLocked(generation) {
		return false
	}
	s.lastSeen = time.Now()
	s.in = append(s.in, data...)
	s.received += uint64(len(data))
	s.needAck = true
	return true
}

func (s *Stream) attachmentAliveLocked(generation uint64) bool {
	return s.generation == generation && s.broken != generation && s.failed == nil
}

func (s *Stream) acceptAckLocked(value uint64) error {
	end := s.outBase + uint64(len(s.out))
	if value < s.outBase || value > end {
		return fmt.Errorf(
			"%w: acknowledged %d outside %d to %d", ErrOutOfSync, value, s.outBase, end,
		)
	}
	s.out = s.out[value-s.outBase:]
	s.outBase = value
	return nil
}

func (s *Stream) watch(transport io.Closer, generation uint64, stop <-chan struct{}) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		s.mu.Lock()
		if s.generation != generation {
			s.mu.Unlock()
			return
		}
		blocked := len(s.in) >= s.opts.ReceiveBuffer
		silent := time.Since(s.lastSeen) > s.opts.SilenceLimit
		s.cond.Broadcast()
		s.mu.Unlock()
		if silent && !blocked {
			_ = transport.Close()
			return
		}
	}
}

func writeFrame(w io.Writer, kind byte, value uint64, data []byte) error {
	frame := make([]byte, headerSize+len(data))
	frame[0] = kind
	binary.BigEndian.PutUint64(frame[1:], value)
	copy(frame[headerSize:], data)
	_, err := w.Write(frame)
	return err
}

func readHeader(r io.Reader) (kind byte, value uint64, err error) {
	var header [headerSize]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, 0, err
	}
	kind, value = header[0], binary.BigEndian.Uint64(header[1:])
	return kind, value, nil
}

func (s *Stream) finishedLocked() bool {
	return s.remoteClosed || s.failed != nil || (s.localClosed && s.closeSent)
}
