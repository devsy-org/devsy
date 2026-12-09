package gateway

import (
	"errors"
	"time"
)

// ErrWorkspaceGone is returned by a Resolver for a missing workspace UID.
var ErrWorkspaceGone = errors.New("workspace no longer exists")

// Admission limits.
const (
	DefaultMaxHandshakes          = 16
	DefaultMaxConnections         = 64
	DefaultMaxConnectionsPerGrant = 8
	DefaultMaxChannels            = 32
	DefaultPreAuthDeadline        = 10 * time.Second
)

// Limits bounds what unauthenticated and authenticated peers may hold open.
// MaxConnectionsPerGrant keeps one grant from using every connection slot.
type Limits struct {
	MaxHandshakes          int
	MaxConnections         int
	MaxConnectionsPerGrant int
	MaxChannels            int
	PreAuthDeadline        time.Duration
}

// withDefaults fills zero fields.
func (l Limits) withDefaults() Limits {
	if l.MaxHandshakes <= 0 {
		l.MaxHandshakes = DefaultMaxHandshakes
	}
	if l.MaxConnections <= 0 {
		l.MaxConnections = DefaultMaxConnections
	}
	if l.MaxConnectionsPerGrant <= 0 {
		l.MaxConnectionsPerGrant = DefaultMaxConnectionsPerGrant
	}
	if l.MaxChannels <= 0 {
		l.MaxChannels = DefaultMaxChannels
	}
	if l.PreAuthDeadline <= 0 {
		l.PreAuthDeadline = DefaultPreAuthDeadline
	}

	return l
}

// slots is a non-blocking counting semaphore.
type slots chan struct{}

func newSlots(n int) slots { return make(slots, n) }

func (s slots) tryAcquire() bool {
	select {
	case s <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s slots) release() { <-s }
