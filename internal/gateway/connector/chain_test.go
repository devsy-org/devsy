package connector

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/internal/tunnel"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func TestClassifyFinalError(t *testing.T) {
	base := errors.New("handshake failed")

	err := classifyFinalError(base, "Error: unknown flag: --require-uid\n")
	require.ErrorIs(t, err, ErrAgentTooOld)
	guestErr, ok := errors.AsType[*gateway.GuestError](err)
	require.True(t, ok, "the guest must get a readable message")
	require.Contains(t, guestErr.Message, "too old")

	err = classifyFinalError(
		base,
		"Error: identity mismatch: required uid=1000 gid=1000, running as uid=0 gid=0",
	)
	require.ErrorIs(t, err, ErrIdentityMismatch)

	err = classifyFinalError(base, "something else")
	require.Equal(t, base, err)
}

func TestCapBufferKeepsOnlyTheStart(t *testing.T) {
	b := &capBuffer{}
	n, err := b.Write([]byte(strings.Repeat("a", stderrCap-1)))
	require.NoError(t, err)
	require.Equal(t, stderrCap-1, n)
	n, err = b.Write([]byte("bcdef"))
	require.NoError(t, err)
	require.Equal(t, 5, n, "writers are never told about the cap")
	require.Len(t, b.String(), stderrCap)
	n, err = b.Write([]byte("more"))
	require.NoError(t, err)
	require.Equal(t, 4, n)
	require.Len(t, b.String(), stderrCap)
}

func TestOpenChainReturnsRunnerFailure(t *testing.T) {
	boom := errors.New("provider failed")
	_, err := openChain(context.Background(), func(context.Context, tunnel.Handler) error {
		return boom
	}, finalSpec{})
	require.ErrorIs(t, err, boom)

	_, err = openChain(context.Background(), func(context.Context, tunnel.Handler) error {
		return nil
	}, finalSpec{})
	require.ErrorIs(t, err, errClosedBeforeReady)
}

func TestOpenChainStopsWhenCallerCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	exited := make(chan struct{})
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	_, err := openChain(ctx, func(rctx context.Context, _ tunnel.Handler) error {
		<-rctx.Done()
		close(exited)

		return rctx.Err()
	}, finalSpec{})
	require.ErrorIs(t, err, context.Canceled)
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("the transport chain was left running")
	}
}

// container is an intermediate SSH server. Its exec handler decides what the
// "final server command" does.
type container struct {
	t        *testing.T
	hostKey  ssh.Signer
	command  atomic.Value
	behave   func(cmd string, ch ssh.Channel)
	finished chan struct{}
	once     sync.Once
}

func newContainer(t *testing.T, behave func(string, ssh.Channel)) *container {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(priv)
	require.NoError(t, err)

	return &container{t: t, hostKey: signer, behave: behave, finished: make(chan struct{})}
}

// intermediate returns a client connected to this container.
func (c *container) intermediate() *ssh.Client {
	c.t.Helper()
	srvSide, cliSide := socketPair(c.t)
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(c.hostKey)
	go c.serve(srvSide, cfg)
	conn, chans, reqs, err := ssh.NewClientConn(cliSide, "container", &ssh.ClientConfig{
		User:            "root",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // in-memory test peer
	})
	require.NoError(c.t, err)

	return ssh.NewClient(conn, chans, reqs)
}

func (c *container) serve(raw net.Conn, cfg *ssh.ServerConfig) {
	sc, chans, reqs, err := ssh.NewServerConn(raw, cfg)
	if err != nil {
		return
	}
	defer func() { _ = sc.Close() }()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, creqs, err := nc.Accept()
		if err != nil {
			continue
		}
		go c.exec(ch, creqs)
	}
}

func (c *container) exec(ch ssh.Channel, reqs <-chan *ssh.Request) {
	for r := range reqs {
		if r.Type != "exec" {
			_ = r.Reply(false, nil)

			continue
		}
		var cmd struct{ Value string }
		_ = ssh.Unmarshal(r.Payload, &cmd)
		c.command.Store(cmd.Value)
		_ = r.Reply(true, nil)
		c.behave(cmd.Value, ch)
		c.once.Do(func() { close(c.finished) })

		return
	}
}

func socketPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := ln.Accept()
		accepted <- c
	}()
	client, err := net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)

	return <-accepted, client
}

// chanConn adapts an SSH channel to the net.Conn an SSH server needs.
type chanConn struct{ ssh.Channel }

func (chanConn) LocalAddr() net.Addr              { return &net.UnixAddr{Name: "stdio"} }
func (chanConn) RemoteAddr() net.Addr             { return &net.UnixAddr{Name: "stdio"} }
func (chanConn) SetDeadline(time.Time) error      { return nil }
func (chanConn) SetReadDeadline(time.Time) error  { return nil }
func (chanConn) SetWriteDeadline(time.Time) error { return nil }

// innerServer runs an SSH server on the exec channel, like the real
// `internal ssh-server --stdio`, answering "echo" sessions.
func innerServer(t *testing.T) func(string, ssh.Channel) {
	return func(_ string, ch ssh.Channel) {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		signer, err := ssh.NewSignerFromKey(priv)
		require.NoError(t, err)
		cfg := &ssh.ServerConfig{NoClientAuth: true}
		cfg.AddHostKey(signer)
		sc, chans, reqs, err := ssh.NewServerConn(chanConn{ch}, cfg)
		if err != nil {
			return
		}
		defer func() { _ = sc.Close() }()
		go ssh.DiscardRequests(reqs)
		for nc := range chans {
			sch, sreqs, err := nc.Accept()
			if err != nil {
				continue
			}
			go func() {
				for r := range sreqs {
					_ = r.Reply(true, nil)
					_, _ = io.WriteString(sch, "hi")
					_, _ = sch.SendRequest(
						"exit-status",
						false,
						ssh.Marshal(struct{ Status uint32 }{0}),
					)
					_ = sch.Close()
				}
			}()
		}
	}
}

func runIntermediate(c *container) runner {
	return func(ctx context.Context, h tunnel.Handler) error {
		client := c.intermediate()
		defer func() { _ = client.Close() }()

		return h(ctx, client)
	}
}

func testSpec() finalSpec {
	return finalSpec{
		command: tunnel.ServerCommandOptions{
			Workdir: "/workspaces/app", User: testUser,
			Require: &tunnel.RequiredIdentity{UID: 1000, GID: 1000},
		},
		user: testUser,
	}
}

func TestOpenChainConnectsFinalServerAndClosesEveryLayerOnce(t *testing.T) {
	c := newContainer(t, innerServer(t))
	var readyCalls atomic.Int32
	spec := testSpec()
	spec.onReady = func() { readyCalls.Add(1) }

	bc, err := openChain(context.Background(), runIntermediate(c), spec)
	require.NoError(t, err)
	require.Equal(t, int32(1), readyCalls.Load())

	cmd, _ := c.command.Load().(string)
	require.Contains(t, cmd, "su -c", "the privileged runtime switches to the grant's account once")
	require.Contains(t, cmd, "--require-uid=1000")
	require.Contains(t, cmd, "--track-activity")

	sess, err := bc.Client.NewSession()
	require.NoError(t, err)
	out, err := sess.Output("anything")
	require.NoError(t, err)
	require.Equal(t, "hi", string(out), "channels are served by the final server")

	require.NoError(t, bc.Close())
	require.NoError(t, bc.Close(), "close is idempotent")
	select {
	case <-c.finished:
	case <-time.After(5 * time.Second):
		t.Fatal("the final server command was not released")
	}
}

func TestOpenChainReportsOldAgentAndIdentityMismatch(t *testing.T) {
	cases := map[string]struct {
		stderr string
		want   error
	}{
		"old agent": {"Error: unknown flag: --require-uid\n", ErrAgentTooOld},
		"mismatch": {
			"Error: identity mismatch: required uid=1000 gid=1000, running as uid=0 gid=0\n",
			ErrIdentityMismatch,
		},
	}
	for name, tc := range cases {
		c := newContainer(t, func(_ string, ch ssh.Channel) {
			_, _ = io.WriteString(ch.Stderr(), tc.stderr)
			_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{1}))
			_ = ch.Close()
		})
		_, err := openChain(context.Background(), runIntermediate(c), testSpec())
		require.ErrorIs(t, err, tc.want, name)
	}
}
