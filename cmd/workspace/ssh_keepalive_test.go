package workspace

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os/user"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/ssh"
	"github.com/devsy-org/devsy/pkg/log"
	sshserver "github.com/devsy-org/devsy/pkg/ssh/server"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	gossh "golang.org/x/crypto/ssh"
)

var keepAliveTestOptions = sshKeepAliveOptions{
	interval:     5 * time.Millisecond,
	probeTimeout: 2 * time.Second,
	maxFailures:  3,
}

const keepAliveTestWait = 5 * time.Second

type keepAliveTestClient struct {
	started  chan struct{}
	results  chan error
	release  chan struct{}
	requests atomic.Int32
	closes   atomic.Int32
}

func newKeepAliveTestClient(t *testing.T) *keepAliveTestClient {
	t.Helper()
	client := &keepAliveTestClient{
		started: make(chan struct{}),
		results: make(chan error),
		release: make(chan struct{}),
	}
	t.Cleanup(func() { close(client.release) })
	return client
}

func (c *keepAliveTestClient) SendRequest(string, bool, []byte) (bool, []byte, error) {
	c.requests.Add(1)
	select {
	case c.started <- struct{}{}:
	case <-c.release:
		return false, nil, context.Canceled
	}
	select {
	case err := <-c.results:
		return err == nil, nil, err
	case <-c.release:
		return false, nil, context.Canceled
	}
}

func (c *keepAliveTestClient) Close() error {
	c.closes.Add(1)
	return nil
}

func runKeepAliveTest(
	t *testing.T, client *keepAliveTestClient, opts sshKeepAliveOptions,
) (context.CancelFunc, <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		startSSHKeepAliveWithOptions(ctx, client, opts)
	}()
	t.Cleanup(cancel)
	return cancel, done
}

func (c *keepAliveTestClient) awaitProbe(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-c.started:
	case <-done:
		t.Fatal("keepalive stopped before the next probe")
	case <-time.After(keepAliveTestWait):
		t.Fatal("keepalive did not start the next probe")
	}
	require.Zero(t, c.closes.Load())
}

func (c *keepAliveTestClient) reply(t *testing.T, err error) {
	t.Helper()
	select {
	case c.results <- err:
	case <-time.After(keepAliveTestWait):
		t.Fatal("keepalive probe did not accept a reply")
	}
}

func (c *keepAliveTestClient) awaitStop(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-c.started:
		t.Fatal("keepalive started an unexpected probe")
	case <-time.After(keepAliveTestWait):
		t.Fatal("keepalive did not stop")
	}
}

func TestSSHKeepAliveClosesAtFailureLimit(t *testing.T) {
	logs := log.InitTestObserved(t, zapcore.ErrorLevel)
	opts := keepAliveTestOptions
	client := newKeepAliveTestClient(t)
	_, done := runKeepAliveTest(t, client, opts)
	probeErr := errors.New("keepalive transport failure")
	wantLogs := make([]string, 0, opts.maxFailures+1)

	for range opts.maxFailures {
		client.awaitProbe(t, done)
		client.reply(t, probeErr)
		wantLogs = append(wantLogs, "failed to send keepalive: "+probeErr.Error())
	}
	closeMessage := fmt.Sprintf(
		"SSH keepalive failed %d consecutive times; closing client",
		opts.maxFailures,
	)
	wantLogs = append(wantLogs, closeMessage)

	client.awaitStop(t, done)
	require.EqualValues(t, opts.maxFailures, client.requests.Load())
	require.EqualValues(t, 1, client.closes.Load())
	require.Equal(t, wantLogs, keepAliveErrorMessages(logs))
}

func TestSSHKeepAliveSuccessResetsFailures(t *testing.T) {
	client := newKeepAliveTestClient(t)
	_, done := runKeepAliveTest(t, client, keepAliveTestOptions)
	probeErr := errors.New("keepalive transport failure")

	for _, err := range []error{probeErr, probeErr, nil, probeErr, probeErr, probeErr} {
		client.awaitProbe(t, done)
		client.reply(t, err)
	}

	client.awaitStop(t, done)
	require.EqualValues(t, 6, client.requests.Load())
	require.EqualValues(t, 1, client.closes.Load())
}

func keepAliveErrorMessages(logs *observer.ObservedLogs) []string {
	var messages []string
	for _, entry := range logs.All() {
		if strings.HasPrefix(entry.Message, "failed to send keepalive") ||
			strings.HasPrefix(entry.Message, "SSH keepalive failed") {
			messages = append(messages, entry.Message)
		}
	}
	return messages
}

func TestSSHKeepAliveCanceledProbeIsSilent(t *testing.T) {
	logs := log.InitTestObserved(t, zapcore.ErrorLevel)

	client := newKeepAliveTestClient(t)
	opts := keepAliveTestOptions
	opts.maxFailures = 1
	cancel, done := runKeepAliveTest(t, client, opts)
	client.awaitProbe(t, done)

	cancel()
	client.awaitStop(t, done)
	require.Empty(t, keepAliveErrorMessages(logs), "canceled probe logged a failure")
	require.EqualValues(t, 1, client.requests.Load())
	require.Zero(t, client.closes.Load())
}

func TestSSHKeepAliveCanceledBeforeTick(t *testing.T) {
	client := newKeepAliveTestClient(t)
	opts := keepAliveTestOptions
	opts.interval = time.Hour
	cancel, done := runKeepAliveTest(t, client, opts)

	cancel()
	client.awaitStop(t, done)
	require.Zero(t, client.requests.Load())
	require.Zero(t, client.closes.Load())
}

func TestCheckKeepAliveResponse(t *testing.T) {
	t.Parallel()

	transportErr := errors.New("connection closed")
	tests := []struct {
		name string
		ok   bool
		err  error
		want error
	}{
		{name: "positive reply", ok: true},
		{name: "negative reply proves peer liveness", ok: false},
		{
			name: "positive reply with transport error",
			ok:   true,
			err:  transportErr,
			want: transportErr,
		},
		{
			name: "negative reply with transport error",
			ok:   false,
			err:  transportErr,
			want: transportErr,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := checkKeepAliveResponse(tt.ok, tt.err)
			if tt.want == nil {
				if got != nil {
					t.Fatalf("checkKeepAliveResponse() = %v, want nil", got)
				}
				return
			}
			if got == nil || !errors.Is(got, tt.want) {
				t.Fatalf("checkKeepAliveResponse() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCheckKeepAliveResponseWithDevsySSHServer(t *testing.T) {
	t.Parallel()

	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	hostKeyBlock, err := gossh.MarshalPrivateKey(hostKey, "test host key")
	require.NoError(t, err)
	hostKeyPEM := pem.EncodeToMemory(hostKeyBlock)
	hostSigner, err := gossh.NewSignerFromKey(hostKey)
	require.NoError(t, err)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()

	server, err := sshserver.NewServer(listener.Addr().String(), sshserver.ServerOptions{
		HostKey: hostKeyPEM,
		Workdir: t.TempDir(),
	})
	require.NoError(t, err)

	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(listener) }()

	currentUser, err := user.Current()
	require.NoError(t, err)
	client, err := gossh.Dial("tcp", listener.Addr().String(), &gossh.ClientConfig{
		User:            currentUser.Username,
		HostKeyCallback: gossh.FixedHostKey(hostSigner.PublicKey()),
		Timeout:         2 * time.Second,
	})
	require.NoError(t, err)
	defer func() {
		_ = client.Close()
		_ = server.Shutdown(context.Background())
		select {
		case err := <-serveDone:
			if !errors.Is(err, ssh.ErrServerClosed) {
				t.Errorf("SSH server exit = %v, want %v", err, ssh.ErrServerClosed)
			}
		case <-time.After(2 * time.Second):
			t.Error("SSH server did not shut down")
		}
	}()

	ok, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
	require.NoError(t, err)
	require.False(t, ok, "the production server should reject its unsupported keepalive request")
	require.NoError(t, checkKeepAliveResponse(ok, err))

	session, err := client.NewSession()
	require.NoError(t, err)
	require.NoError(t, session.Run("true"))
	_ = session.Close()
}
