package machine

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func serveOneCommand(transportConn net.Conn, onExec func(ssh.Channel)) error {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return err
	}
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	conn, channels, requests, err := ssh.NewServerConn(transportConn, config)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	go ssh.DiscardRequests(requests)
	for newChannel := range channels {
		channel, channelRequests, err := newChannel.Accept()
		if err != nil {
			return err
		}
		for request := range channelRequests {
			_ = request.Reply(true, nil)
			if request.Type == "exec" {
				onExec(channel)
				return nil
			}
		}
	}
	return nil
}

func runAgainst(ctx context.Context, t *testing.T, onExec func(ssh.Channel)) error {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = serveOneCommand(conn, onExec)
	}()

	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	return StartSSHSession(ctx, StartSSHSessionOptions{
		Command: "work",
		Stderr:  io.Discard,
		Exec: func(_ context.Context, stdin io.Reader, stdout, _ io.Writer) error {
			conn, err := net.Dial("tcp", listener.Addr().String())
			if err != nil {
				return err
			}
			defer func() { _ = conn.Close() }()
			go func() { _, _ = io.Copy(conn, stdin) }()
			_, err = io.Copy(stdout, conn)
			return err
		},
	})
}

func exitWith(status byte) func(ssh.Channel) {
	return func(channel ssh.Channel) {
		_, _ = channel.SendRequest("exit-status", false, []byte{0, 0, 0, status})
		_ = channel.Close()
	}
}

func TestStartSSHSessionKeepsRemoteExitStatus(t *testing.T) {
	require.NoError(t, runAgainst(t.Context(), t, exitWith(0)))

	err := runAgainst(t.Context(), t, exitWith(7))

	var exitErr *ssh.ExitError
	require.ErrorAs(t, err, &exitErr)
	require.Equal(t, 7, exitErr.ExitStatus())
}

func TestStartSSHSessionFailsWhenLinkClosesWithoutExitStatus(t *testing.T) {
	err := runAgainst(t.Context(), t, func(ssh.Channel) {})

	require.ErrorIs(t, err, clierr.ErrConnectionLost)
}

func TestStartSSHSessionFailsWhenOuterTransportCancelsIt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	release := make(chan struct{})
	defer close(release)

	err := runAgainst(ctx, t, func(ssh.Channel) {
		time.Sleep(200 * time.Millisecond)
		cancel()
		<-release
	})

	require.ErrorIs(t, err, clierr.ErrConnectionLost)
}
