package ssh

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devsy-org/devsy/internal/transport"
	xssh "golang.org/x/crypto/ssh"
)

type SessionConnOptions struct {
	Command string
	Env     map[string]string
	Stderr  io.Writer
}

type sessionConn struct {
	stdin   io.WriteCloser
	stdout  io.Reader
	session *xssh.Session
	cancel  context.CancelFunc

	// writeMu orders Write against the EOF sent by Close: x/crypto sets
	// channel.sentEOF in CloseWrite without a lock.
	writeMu   sync.Mutex
	closed    atomic.Bool
	closeOnce sync.Once
	waitOnce  sync.Once
	waitDone  chan struct{}
	waitErr   error
}

// startedSession bundles a started SSH session together with its stdin/stdout
// pipes, which must be created before Session.Start is called.
type startedSession struct {
	session *xssh.Session
	stdin   io.WriteCloser
	stdout  io.Reader
}

// OpenSessionConn exposes a long-lived command on an existing SSH client as a
// managed connection. Closing it never closes the parent client.
func OpenSessionConn(
	ctx context.Context,
	client *xssh.Client,
	opts SessionConnOptions,
) (transport.ManagedConn, error) {
	if err := validateSessionConn(client, opts); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	started, err := startSession(client, opts)
	if err != nil {
		return nil, err
	}

	sessionCtx, cancel := context.WithCancel(ctx)
	conn := &sessionConn{
		stdin: started.stdin, stdout: started.stdout, session: started.session, cancel: cancel,
		waitDone: make(chan struct{}),
	}
	go func() {
		<-sessionCtx.Done()
		_ = conn.Close()
	}()
	return conn, nil
}

func validateSessionConn(client *xssh.Client, opts SessionConnOptions) error {
	if client == nil {
		return fmt.Errorf("ssh client is required")
	}
	if opts.Command == "" {
		return fmt.Errorf("command is required")
	}
	return nil
}

func startSession(
	client *xssh.Client,
	opts SessionConnOptions,
) (*startedSession, error) {
	session, err := client.NewSession()
	if err != nil {
		return nil, fmt.Errorf("create ssh session: %w", err)
	}
	session.Stderr = opts.Stderr
	stdin, err := session.StdinPipe()
	if err != nil {
		_ = session.Close()
		return nil, fmt.Errorf("create ssh session stdin: %w", err)
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		_ = session.Close()
		return nil, fmt.Errorf("create ssh session stdout: %w", err)
	}
	for key, value := range opts.Env {
		if err := session.Setenv(key, value); err != nil {
			_ = stdin.Close()
			_ = session.Close()
			return nil, fmt.Errorf("set ssh session environment %q: %w", key, err)
		}
	}
	if err := session.Start(opts.Command); err != nil {
		_ = stdin.Close()
		_ = session.Close()
		return nil, fmt.Errorf("start ssh session: %w", err)
	}
	return &startedSession{session: session, stdin: stdin, stdout: stdout}, nil
}

func (c *sessionConn) Read(p []byte) (int, error) { return c.stdout.Read(p) }

func (c *sessionConn) Write(p []byte) (int, error) {
	// Checked before the lock too: a Write stalled on the peer's window holds
	// writeMu, and a Write that starts after Close must not queue behind it.
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	return c.stdin.Write(p)
}

func (c *sessionConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		c.cancel()
		err = c.closeStdin()
		if closeErr := c.session.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	})
	return err
}

func (c *sessionConn) LocalAddr() net.Addr              { return transport.NewAddr("ssh-session") }
func (c *sessionConn) RemoteAddr() net.Addr             { return transport.NewAddr("ssh-session") }
func (c *sessionConn) SetDeadline(time.Time) error      { return os.ErrInvalid }
func (c *sessionConn) SetReadDeadline(time.Time) error  { return os.ErrInvalid }
func (c *sessionConn) SetWriteDeadline(time.Time) error { return os.ErrInvalid }
func (c *sessionConn) Wait() error {
	c.waitOnce.Do(func() {
		c.waitErr = c.session.Wait()
		c.cancel()
		close(c.waitDone)
	})
	<-c.waitDone
	return c.waitErr
}

// closeStdin sends EOF unless a Write is in flight. A Write blocked on the
// peer's window holds writeMu until the channel closes, so waiting for it here
// could hang Close; session.Close right after unblocks that Write.
func (c *sessionConn) closeStdin() error {
	if !c.writeMu.TryLock() {
		return nil
	}
	defer c.writeMu.Unlock()
	return c.stdin.Close()
}

var (
	_ net.Conn              = (*sessionConn)(nil)
	_ transport.ManagedConn = (*sessionConn)(nil)
)
