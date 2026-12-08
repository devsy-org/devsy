package gateway

import (
	"context"
	"sync"

	"golang.org/x/crypto/ssh"
)

// Backend opens the final per-user connection for an admitted grant. It is
// called only after the SSH handshake succeeded and a fresh policy check
// passed. It never runs from the public-key callback.
type Backend interface {
	Open(ctx context.Context, d Decision) (*BackendConn, error)
}

// BackendFunc adapts a function to Backend.
type BackendFunc func(ctx context.Context, d Decision) (*BackendConn, error)

// Open implements Backend.
func (f BackendFunc) Open(ctx context.Context, d Decision) (*BackendConn, error) {
	return f(ctx, d)
}

// GuestError is a backend failure with a message that is safe and useful to
// show the guest. The connection stays up long enough to deliver it, and every
// channel is still refused: there is no fallback backend.
type GuestError struct {
	Message string
	Err     error
}

// Error falls back to Message when no cause was recorded.
func (e *GuestError) Error() string {
	if e.Err == nil {
		return e.Message
	}

	return e.Err.Error()
}

func (e *GuestError) Unwrap() error { return e.Err }

// BackendConn is one connection to the final per-user SSH server of a
// workspace. Channels are opened only through Client. Close is idempotent and
// tears down every layer behind the client.
type BackendConn struct {
	Client *ssh.Client

	once    sync.Once
	closeFn func() error
	err     error
}

// NewBackendConn wraps client with a close function that releases every
// layer beneath it. closeFn may be nil.
func NewBackendConn(client *ssh.Client, closeFn func() error) *BackendConn {
	return &BackendConn{Client: client, closeFn: closeFn}
}

// Close releases the client and all layers behind it exactly once.
func (b *BackendConn) Close() error {
	b.once.Do(func() {
		if b.Client != nil {
			_ = b.Client.Close()
		}
		if b.closeFn != nil {
			b.err = b.closeFn()
		}
	})

	return b.err
}

// WorkspaceInfo is what a Resolver reports about a live workspace.
type WorkspaceInfo struct {
	ID string
}

// Resolver looks workspaces up by their stable UID inside an explicit
// context. It is used to reconcile grants with deleted or renamed workspaces.
type Resolver interface {
	// Lookup returns ErrWorkspaceGone when the UID no longer exists.
	Lookup(ctx context.Context, contextName, uid string) (WorkspaceInfo, error)
}
