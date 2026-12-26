package ssh

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	xssh "golang.org/x/crypto/ssh"
)

func TestClientFromManagedConnAllowsDelayedBootstrap(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	serverConfig := testServerConfig(t)
	conn := openManagedTestConn(t, func(ctx context.Context, peer net.Conn) error {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return serveTestSSH(ctx, peer, serverConfig)
	})
	defer func() { _ = conn.Close() }()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dialDone := make(chan struct {
		client *xssh.Client
		err    error
	}, 1)
	go func() {
		client, err := ClientFromManagedConn(ctx, conn, ManagedClientOptions{
			HandshakeIdleTimeout: 2 * time.Second,
			HandshakeMaxTimeout:  10 * time.Second,
		})
		dialDone <- struct {
			client *xssh.Client
			err    error
		}{client: client, err: err}
	}()

	<-started
	select {
	case result := <-dialDone:
		if result.client != nil {
			_ = result.client.Close()
		}
		t.Fatalf("managed dial ended during bootstrap: %v", result.err)
	case <-time.After(500 * time.Millisecond):
	}
	close(release)

	select {
	case result := <-dialDone:
		require.NoError(t, result.err)
		require.NotNil(t, result.client)
		_ = result.client.Close()
	case <-time.After(10 * time.Second):
		t.Fatal("managed SSH handshake did not complete")
	}
}

func TestManagedHandshakeConnTracksActivityAfterPeerStarts(t *testing.T) {
	local, remote := net.Pipe()
	t.Cleanup(func() {
		_ = local.Close()
		_ = remote.Close()
	})

	tracked := &managedHandshakeConn{Conn: local, peerReady: make(chan struct{})}
	tracked.tracking.Store(true)

	clientRead := make(chan struct{})
	go func() {
		defer close(clientRead)
		buf := make([]byte, 64)
		_, _ = remote.Read(buf)
	}()
	_, err := tracked.Write([]byte("SSH-2.0-client\r\n"))
	require.NoError(t, err)
	<-clientRead

	assert.False(t, tracked.peerStarted.Load() || tracked.activity.Load() != nil,
		"bootstrap write started peer tracking or recorded activity")
	select {
	case <-tracked.peerReady:
		t.Fatal("peerReady closed before peer sent protocol data")
	default:
	}

	peerWrite := make(chan error, 1)
	go func() {
		_, err := remote.Write([]byte("SSH-2.0-server\r\n"))
		peerWrite <- err
	}()
	buf := make([]byte, 64)
	n, err := tracked.Read(buf)
	require.NoError(t, err)
	require.Positive(t, n)
	require.NoError(t, <-peerWrite)

	assert.True(t, tracked.peerStarted.Load())
	beforeWrite := tracked.activity.Load()
	require.NotNil(t, beforeWrite)
	select {
	case <-tracked.peerReady:
	default:
		t.Fatal("peerReady remained open after peer activity")
	}

	serverRead := make(chan struct{})
	go func() {
		defer close(serverRead)
		buf := make([]byte, 64)
		_, _ = remote.Read(buf)
	}()
	_, err = tracked.Write([]byte("client handshake data"))
	require.NoError(t, err)
	<-serverRead

	assert.NotSame(t, beforeWrite, tracked.activity.Load())
}

func TestClientFromManagedConnReturnsBootstrapError(t *testing.T) {
	wantErr := errors.New("agent injection failed")
	conn := &resetOnStreamEndManagedConn{
		testManagedConn: openManagedTestConn(t, func(context.Context, net.Conn) error {
			return wantErr
		}),
	}
	defer func() { _ = conn.Close() }()

	_, err := ClientFromManagedConn(context.Background(), conn, ManagedClientOptions{
		HandshakeIdleTimeout: 20 * time.Millisecond,
	})

	require.ErrorIs(t, err, wantErr)
	var timeoutErr *HandshakeTimeoutError
	assert.NotErrorAs(t, err, &timeoutErr)
}

func TestClientFromManagedConnClosesBeforeWaitingForTransport(t *testing.T) {
	local, peer := net.Pipe()
	conn := &waitGateManagedConn{
		Conn: local, waitStarted: make(chan struct{}), waitResult: make(chan error, 1),
		waitReturned: make(chan struct{}), closed: make(chan struct{}),
	}
	defer func() { _ = peer.Close() }()
	t.Cleanup(func() {
		select {
		case <-conn.waitReturned:
		default:
			conn.waitResult <- context.Canceled
		}
		_ = conn.Close()
	})

	peerClosed := make(chan struct{})
	go func() {
		defer close(peerClosed)
		_, _ = readSSHIdentification(peer)
		_ = peer.Close()
	}()

	wantErr := errors.New("container bootstrap failed")
	dialDone := make(chan error, 1)
	go func() {
		_, err := ClientFromManagedConn(context.Background(), conn, ManagedClientOptions{})
		dialDone <- err
	}()

	waitForSignal(t, conn.waitStarted, "managed transport Wait did not start")
	waitForSignal(t, peerClosed, "SSH peer did not close its protocol stream")
	select {
	case <-conn.closed:
	case <-time.After(time.Second):
		conn.waitResult <- wantErr
		t.Fatal("managed connection was not closed before waiting for transport completion")
	}
	select {
	case <-conn.waitReturned:
		t.Fatal("test transport completed before releasing Wait")
	default:
	}

	conn.waitResult <- wantErr
	err := receiveTestError(
		t, dialDone, "managed SSH dial did not finish after transport completion",
	)
	require.ErrorIs(t, err, wantErr)
}

func TestManagedDialerPreservesInvalidBannerErrorWhenTransportCompletesFirst(t *testing.T) {
	sshErr := invalidSSHBannerError(t)
	providerErr := errors.New("managed callback failed")
	local, peer := net.Pipe()
	defer func() { _ = peer.Close() }()
	conn := &waitGateManagedConn{
		Conn: local, waitStarted: make(chan struct{}), waitResult: make(chan error, 1),
		waitReturned: make(chan struct{}), closed: make(chan struct{}),
	}
	tracked := &managedHandshakeConn{Conn: conn, peerReady: make(chan struct{})}
	tracked.peerStarted.Store(true)
	dialer := &managedSSHClientDialer{
		ctx: context.Background(), conn: conn, tracked: tracked,
		result: make(chan handshakeResult, 1), transportDone: make(chan error, 1),
		phase: managedSSHHandshake,
	}
	done := make(chan error, 1)
	go func() {
		_, err := dialer.finishTransport(providerErr)
		done <- err
	}()

	select {
	case <-conn.closed:
	case <-time.After(time.Second):
		t.Fatal("managed connection was not closed")
	}
	dialer.result <- handshakeResult{err: sshErr}
	select {
	case err := <-done:
		require.ErrorIs(t, err, sshErr)
		require.NotErrorIs(t, err, providerErr)
	case <-time.After(time.Second):
		t.Fatal("managed dialer did not collect the completed handshake error")
	}
}

func TestManagedErrorOrFallback(t *testing.T) {
	fallback := errors.New("handshake stream ended")
	concrete := errors.New("managed transport failed")
	live := context.Background()
	canceled, cancel := context.WithCancel(live)
	cancel()
	expired, cancelExpired := context.WithDeadline(live, time.Unix(0, 0))
	defer cancelExpired()
	eof := fmt.Errorf("transport: %w", io.EOF)
	closed := fmt.Errorf("transport: %w", net.ErrClosed)
	unexpectedEOF := fmt.Errorf("transport: %w", io.ErrUnexpectedEOF)
	deadline := context.DeadlineExceeded

	tests := []struct {
		name       string
		ctx        context.Context
		managedErr error
		want       error
	}{
		{"nil returns fallback", live, nil, fallback},
		{"EOF returns fallback", live, eof, fallback},
		{"canceled returns fallback", live, context.Canceled, fallback},
		{"closed returns fallback", live, closed, fallback},
		{"unexpected EOF is returned", live, unexpectedEOF, unexpectedEOF},
		{"deadline exceeded is returned", live, deadline, deadline},
		{"concrete error is returned", live, concrete, concrete},
		{"nil returns context cancellation", canceled, nil, context.Canceled},
		{"EOF returns context cancellation", canceled, eof, context.Canceled},
		{"closed returns context deadline", expired, closed, deadline},
		{"canceled returns context deadline", expired, context.Canceled, deadline},
		{"concrete error wins over cancellation", canceled, concrete, concrete},
		{"concrete error wins over deadline", expired, concrete, concrete},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, managedErrorOrFallback(tt.ctx, tt.managedErr, fallback))
		})
	}
}

func invalidSSHBannerError(t *testing.T) error {
	t.Helper()
	client, peer := net.Pipe()
	defer func() { _ = client.Close() }()
	defer func() { _ = peer.Close() }()
	config, err := ConfigFromKeyBytes(nil)
	require.NoError(t, err)
	go func() {
		_, _ = readSSHIdentification(peer)
		_, _ = io.WriteString(peer, "SSH-"+strings.Repeat("A", 251))
	}()
	_, _, _, err = xssh.NewClientConn(client, "stdio", config)
	require.Error(t, err)
	return err
}

func waitForSignal(t *testing.T, signal <-chan struct{}, failure string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(time.Second):
		t.Fatal(failure)
	}
}

func receiveTestError(t *testing.T, result <-chan error, failure string) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(time.Second):
		t.Fatal(failure)
		return nil
	}
}

type resetOnStreamEndManagedConn struct{ *testManagedConn }

func (c *resetOnStreamEndManagedConn) Read(p []byte) (int, error) {
	n, err := c.testManagedConn.Read(p)
	if isManagedStreamEnd(err) {
		return n, &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
	}
	return n, err
}

func TestClientFromManagedConnTimesOutAfterPeerStartsHandshake(t *testing.T) {
	conn := openManagedTestConn(t, func(ctx context.Context, peer net.Conn) error {
		if _, err := readSSHIdentification(peer); err != nil {
			return err
		}
		if _, err := io.WriteString(peer, "SSH-2.0-managed-test\r\n"); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	})
	defer func() { _ = conn.Close() }()

	_, err := ClientFromManagedConn(context.Background(), conn, ManagedClientOptions{
		HandshakeIdleTimeout: 40 * time.Millisecond,
		HandshakeMaxTimeout:  time.Second,
	})

	var timeoutErr *HandshakeTimeoutError
	require.ErrorAs(t, err, &timeoutErr)
	assert.Equal(t, 40*time.Millisecond, timeoutErr.idle)
}

func TestClientFromManagedConnEnforcesHandshakeMaximum(t *testing.T) {
	conn := openManagedTestConn(t, func(ctx context.Context, peer net.Conn) error {
		if _, err := readSSHIdentification(peer); err != nil {
			return err
		}
		if _, err := io.WriteString(peer, "SSH-2.0-managed-test\r\n"); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	})
	defer func() { _ = conn.Close() }()

	_, err := ClientFromManagedConn(context.Background(), conn, ManagedClientOptions{
		HandshakeIdleTimeout: 500 * time.Millisecond,
		HandshakeMaxTimeout:  40 * time.Millisecond,
	})

	var timeoutErr *HandshakeTimeoutError
	require.ErrorAs(t, err, &timeoutErr)
	assert.Equal(t, 40*time.Millisecond, timeoutErr.idle)
}

func TestClientFromManagedConnCancellationClosesTransport(t *testing.T) {
	callbackDone := make(chan struct{})
	conn := openManagedTestConn(t, func(ctx context.Context, _ net.Conn) error {
		defer close(callbackDone)
		<-ctx.Done()
		return ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	dialDone := make(chan error, 1)
	go func() {
		_, err := ClientFromManagedConn(ctx, conn, ManagedClientOptions{})
		dialDone <- err
	}()

	cancel()
	select {
	case err := <-dialDone:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("managed SSH dial did not stop after cancellation")
	}
	select {
	case <-callbackDone:
	case <-time.After(time.Second):
		t.Fatal("managed transport callback was not terminated")
	}
	_ = conn.Close()
}

type testManagedConn struct {
	net.Conn
	peer   net.Conn
	cancel context.CancelFunc
	done   chan error
	once   sync.Once
}

func (c *testManagedConn) Wait() error { return <-c.done }

func (c *testManagedConn) Close() error {
	var err error
	c.once.Do(func() {
		c.cancel()
		err = c.Conn.Close()
		_ = c.peer.Close()
	})
	return err
}

func openManagedTestConn(
	t *testing.T,
	callback func(context.Context, net.Conn) error,
) *testManagedConn {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	clientConn, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	peer, err := listener.Accept()
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	conn := &testManagedConn{
		Conn: clientConn, peer: peer, cancel: cancel, done: make(chan error, 1),
	}
	go func() {
		err := callback(ctx, peer)
		conn.done <- err
		_ = peer.Close()
	}()
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func testServerConfig(t *testing.T) *xssh.ServerConfig {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	signer, err := xssh.NewSignerFromKey(key)
	require.NoError(t, err)
	config := &xssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	return config
}

func serveTestSSH(ctx context.Context, peer net.Conn, config *xssh.ServerConfig) error {
	serverConn, channels, requests, err := xssh.NewServerConn(peer, config)
	if err != nil {
		return err
	}
	go xssh.DiscardRequests(requests)
	go func() {
		for channel := range channels {
			_ = channel.Reject(xssh.UnknownChannelType, "test")
		}
	}()
	<-ctx.Done()
	_ = serverConn.Close()
	return ctx.Err()
}

func readSSHIdentification(conn net.Conn) (string, error) {
	return bufio.NewReader(conn).ReadString('\n')
}

func TestApplicationCodeUsesManagedSSHDialer(t *testing.T) {
	root := filepath.Clean(filepath.Join("..", ".."))
	managedCallSites := []string{
		"cmd/machine/ssh.go",
		"cmd/workspace/ssh.go",
		"internal/devcontainer/sshtunnel/sshtunnel.go",
		"internal/tunnel/container.go",
		"internal/tunnel/direct.go",
	}
	for _, callSite := range managedCallSites {
		path := filepath.Join(root, callSite)
		contents, err := os.ReadFile( // #nosec G304 -- path comes from the repository walk root.
			path,
		)
		require.NoError(t, err)
		if strings.Contains(string(contents), ".ClientFromConn(") {
			t.Errorf(
				"%s uses ClientFromConn on a managed SSH call site; use ClientFromManagedConn",
				path,
			)
		}
	}
}

type waitGateManagedConn struct {
	net.Conn
	waitStarted  chan struct{}
	waitResult   chan error
	waitReturned chan struct{}
	closed       chan struct{}
	closeOnce    sync.Once
}

func (c *waitGateManagedConn) Wait() error {
	close(c.waitStarted)
	err := <-c.waitResult
	close(c.waitReturned)
	return err
}

func (c *waitGateManagedConn) Close() error {
	c.closeOnce.Do(func() {
		close(c.closed)
		_ = c.Conn.Close()
	})
	return nil
}
