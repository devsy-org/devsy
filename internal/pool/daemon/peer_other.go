//go:build !linux && !darwin

package daemon

import (
	"errors"
	"net"
)

func peerUID(net.Conn) (int64, error) {
	return 0, errors.New("pool peer credentials unavailable")
}
