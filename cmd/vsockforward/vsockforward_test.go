//go:build linux

package vsockforward

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestServeRefusesAPortHeldByAnotherProgram(t *testing.T) {
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	port := uint32(listener.Addr().(*net.TCPAddr).Port) // #nosec G115 -- a port number

	require.Error(t, serve(context.Background(), port))
}
