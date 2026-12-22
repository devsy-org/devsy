package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

type Callback func(ctx context.Context, stdin io.Reader, stdout io.Writer) error

type CallbackConnOptions struct {
	LocalAddr  net.Addr
	RemoteAddr net.Addr
	// CloseGrace, when positive, lets the callback finish on its own after
	// Close: its stdin reports EOF at once and its context is cancelled only
	// if it is still running when the grace period ends. Zero cancels
	// immediately. Cancelling the parent context is always immediate.
	CloseGrace time.Duration
}

type callbackConn struct {
	local  net.Conn
	remote net.Conn
	cancel context.CancelFunc
	state  *managedState

	closeGrace   time.Duration
	callbackDone <-chan struct{}
}

func OpenCallbackConn(
	ctx context.Context,
	callback Callback,
	opts CallbackConnOptions,
) (ManagedConn, error) {
	if callback == nil {
		return nil, fmt.Errorf("callback is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	local, remote := net.Pipe()
	callbackCtx, cancel := context.WithCancel(ctx)
	callbackDone := make(chan struct{})
	conn := &callbackConn{
		local:        local,
		remote:       remote,
		cancel:       cancel,
		state:        newManagedState(),
		closeGrace:   opts.CloseGrace,
		callbackDone: callbackDone,
	}
	go func() {
		select {
		case <-callbackCtx.Done():
			_ = conn.Close()
		case <-callbackDone:
		}
	}()
	go func() {
		defer close(callbackDone)
		err := callback(callbackCtx, remote, remote)
		conn.state.finish(err)
		_ = remote.Close()
	}()
	return &addrConn{Conn: conn, local: opts.LocalAddr, remote: opts.RemoteAddr}, nil
}

func (c *callbackConn) Read(p []byte) (int, error)  { return c.local.Read(p) }
func (c *callbackConn) Write(p []byte) (int, error) { return c.local.Write(p) }

func (c *callbackConn) Close() error {
	var err error
	c.state.closeOnce.Do(func() {
		if c.closeGrace > 0 {
			// Closing only our end gives the callback EOF rather than a
			// closed-pipe error on stdin.
			err = c.local.Close()
			go c.cancelAfterGrace()
			return
		}
		c.cancel()
		if closeErr := c.local.Close(); closeErr != nil {
			err = closeErr
		}
		if closeErr := c.remote.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	})
	return err
}

func (c *callbackConn) LocalAddr() net.Addr                { return netPipeAddr{} }
func (c *callbackConn) RemoteAddr() net.Addr               { return netPipeAddr{} }
func (c *callbackConn) SetDeadline(t time.Time) error      { return c.local.SetDeadline(t) }
func (c *callbackConn) SetReadDeadline(t time.Time) error  { return c.local.SetReadDeadline(t) }
func (c *callbackConn) SetWriteDeadline(t time.Time) error { return c.local.SetWriteDeadline(t) }
func (c *callbackConn) Wait() error                        { return c.state.wait() }

func (c *callbackConn) cancelAfterGrace() {
	timer := time.NewTimer(c.closeGrace)
	defer timer.Stop()
	select {
	case <-c.callbackDone:
	case <-timer.C:
	}
	c.cancel()
}

type netPipeAddr struct{}

func (netPipeAddr) Network() string { return networkName }
func (netPipeAddr) String() string  { return "callback" }

type addrConn struct {
	net.Conn
	local  net.Addr
	remote net.Addr
}

func (c *addrConn) LocalAddr() net.Addr {
	if c.local != nil {
		return c.local
	}
	return c.Conn.LocalAddr()
}

func (c *addrConn) RemoteAddr() net.Addr {
	if c.remote != nil {
		return c.remote
	}
	return c.Conn.RemoteAddr()
}

func (c *addrConn) Wait() error {
	return c.Conn.(ManagedConn).Wait()
}

func (c *addrConn) CloseWrite() error {
	if closeWriter, ok := c.Conn.(CloseWriter); ok {
		return closeWriter.CloseWrite()
	}
	return fmt.Errorf("close write: %w", errors.ErrUnsupported)
}

func (c *addrConn) PID() int {
	if process, ok := c.Conn.(ProcessInfo); ok {
		return process.PID()
	}
	return 0
}
