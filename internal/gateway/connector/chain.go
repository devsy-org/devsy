package connector

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/internal/transport"
	"github.com/devsy-org/devsy/internal/tunnel"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
	"golang.org/x/crypto/ssh"
)

const (
	stderrCap        = 4 << 10
	chainCloseWait   = 10 * time.Second
	stderrErrorBytes = 300

	agentTooOldMessage = "this workspace's agent is too old for gateway access; upgrade it"
)

// runner drives one transport chain and calls the handler with the
// intermediate container client.
type runner func(ctx context.Context, handler tunnel.Handler) error

// openChain runs the transport chain on its own goroutine and returns once
// the final per-user client is ready. Closing the result cancels the chain
// and waits, boundedly, for every layer to unwind.
func openChain(ctx context.Context, run runner, spec finalSpec) (*gateway.BackendConn, error) {
	runCtx, cancel := context.WithCancel(ctx)
	ready := make(chan *ssh.Client, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(runCtx, func(hctx context.Context, intermediate *ssh.Client) error {
			return serveFinal(hctx, intermediate, spec, ready)
		})
	}()
	closeFn := func() error {
		cancel()
		select {
		case err := <-done:
			return ignoreCancel(err)
		case <-time.After(chainCloseWait):
			return errors.New("timed out waiting for the backend to close")
		}
	}
	select {
	case final := <-ready:
		return gateway.NewBackendConn(final, closeFn), nil
	case err := <-done:
		cancel()
		if err == nil {
			err = errClosedBeforeReady
		}

		return nil, err
	case <-ctx.Done():
		_ = closeFn()

		return nil, ctx.Err()
	}
}

func ignoreCancel(err error) error {
	if errors.Is(err, context.Canceled) {
		return nil
	}

	return err
}

// serveFinal starts the final per-user server over the intermediate client
// and hands the resulting SSH client out. It blocks until the connection ends.
func serveFinal(
	ctx context.Context,
	intermediate *ssh.Client,
	spec finalSpec,
	ready chan<- *ssh.Client,
) error {
	stderr := &capBuffer{}
	conn, err := devssh.OpenSessionConn(ctx, intermediate, devssh.SessionConnOptions{
		Command: tunnel.BuildSSHServerCommand(spec.command),
		Stderr:  stderr,
	})
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	var up atomic.Bool
	err = transport.RunManaged(transport.RunManagedOptions{
		Parent:        ctx,
		Conn:          conn,
		TransportSide: transport.SideProvider,
		Metadata:      transport.LogMetadata{Mode: "gateway", TransportImpl: "ssh_session"},
		Handler: func(hctx context.Context) error {
			final, err := devssh.ClientFromManagedConn(
				hctx, conn, devssh.ManagedClientOptions{User: spec.user},
			)
			if err != nil {
				return err
			}
			up.Store(true)
			// Run the callback before publishing readiness, so a caller that
			// sees the connection ready also sees the callback done.
			if spec.onReady != nil {
				spec.onReady()
			}
			ready <- final
			<-hctx.Done()

			return final.Close()
		},
	})
	if err != nil && !up.Load() {
		// Before the connection was up, the managed lifecycle may report the
		// process exit instead of the handshake error. The server's own stderr
		// says why it refused to start.
		return classifyFinalError(err, stderr.String())
	}

	return err
}

// classifyFinalError turns a failed final handshake into an explicit result.
// An agent without the identity guard never gets a retry without it.
func classifyFinalError(err error, stderr string) error {
	switch {
	case strings.Contains(stderr, "unknown flag") && strings.Contains(stderr, "require-uid"):
		return &gateway.GuestError{Message: agentTooOldMessage, Err: ErrAgentTooOld}
	case strings.Contains(stderr, "identity mismatch"):
		return errors.Join(ErrIdentityMismatch, err)
	default:
		return err
	}
}

// capBuffer keeps the first stderrCap bytes the final server wrote.
type capBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *capBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := stderrCap - len(b.buf); room > 0 {
		b.buf = append(b.buf, p[:min(room, len(p))]...)
	}

	return len(p), nil
}

func (b *capBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return string(b.buf)
}
