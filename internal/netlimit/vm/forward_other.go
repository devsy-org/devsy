//go:build !linux

package vm

import (
	"context"
	"errors"
	"net"
)

// Forward only works inside a Linux sandbox.
func Forward(context.Context, net.Listener, uint32) error {
	return errors.New("vsock forwarding needs Linux")
}
