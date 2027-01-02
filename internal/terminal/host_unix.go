//go:build !windows

package terminal

import (
	"encoding/binary"
	"errors"
	"net"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/creack/pty"
)

const (
	historyBytes = 128 * 1024
	writeTimeout = 10 * time.Second
	drainTimeout = time.Second
)

type host struct {
	pty     *os.File
	mu      sync.Mutex
	client  net.Conn
	history history
}

func serve(listener net.Listener, shell *exec.Cmd) error {
	master, err := pty.Start(shell)
	if err != nil {
		return err
	}
	defer func() { _ = master.Close() }()
	h := &host{pty: master, history: history{limit: historyBytes}}

	drained := make(chan struct{})
	go func() {
		defer close(drained)
		h.copyOutput()
	}()
	go h.accept(listener)

	err = shell.Wait()
	select {
	case <-drained:
	case <-time.After(drainTimeout):
	}
	_ = listener.Close()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.drop()
	if _, exited := errors.AsType[*exec.ExitError](err); exited {
		return nil
	}
	return err
}

func (h *host) copyOutput() {
	buf := make([]byte, maxFrame)
	for {
		n, err := h.pty.Read(buf)
		if n > 0 {
			h.mu.Lock()
			h.history.add(buf[:n])
			h.send(buf[:n])
			h.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (h *host) send(p []byte) {
	if h.client == nil {
		return
	}
	_ = h.client.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := h.client.Write(p); err != nil {
		h.drop()
	}
}

func (h *host) drop() {
	if h.client != nil {
		_ = h.client.Close()
		h.client = nil
	}
}

func (h *host) accept(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		h.mu.Lock()
		h.drop()
		h.client = conn
		h.send(h.history.data)
		h.mu.Unlock()
		go h.receive(conn)
	}
}

func (h *host) receive(conn net.Conn) {
	applySize := h.redraw
	for {
		kind, payload, err := readFrame(conn)
		if err != nil {
			break
		}
		switch {
		case kind == frameData:
			_, _ = h.pty.Write(payload)
		case kind == frameSize && len(payload) == sizeBytes:
			if h.owns(conn) {
				applySize(parseSize(payload))
				applySize = h.resize
			}
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.client == conn {
		h.drop()
	}
}

func (h *host) owns(conn net.Conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.client == conn
}

func parseSize(payload []byte) pty.Winsize {
	return pty.Winsize{
		Rows: binary.BigEndian.Uint16(payload),
		Cols: binary.BigEndian.Uint16(payload[2:]),
	}
}

func (h *host) redraw(size pty.Winsize) {
	if size.Rows > 1 {
		_ = pty.Setsize(h.pty, &pty.Winsize{Rows: size.Rows - 1, Cols: size.Cols})
	}
	h.resize(size)
}

func (h *host) resize(size pty.Winsize) {
	_ = pty.Setsize(h.pty, &size)
}
