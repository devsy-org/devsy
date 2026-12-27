package resume

import (
	"encoding/binary"
	"io"
	"time"
)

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
