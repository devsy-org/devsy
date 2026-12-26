//go:build windows

package local

import (
	"fmt"
	"os"
	"testing"

	"github.com/Microsoft/go-winio"
	"github.com/stretchr/testify/require"
)

func TestListenAdmitsCurrentUser(t *testing.T) {
	addr := fmt.Sprintf(`\\.\pipe\devsy-local-test-%d`, os.Getpid())
	listener, err := listen(addr)
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()

	go func() {
		conn, err := listener.Accept()
		if err == nil {
			_ = conn.Close()
		}
	}()

	conn, err := winio.DialPipe(addr, nil)
	require.NoError(t, err)
	require.NoError(t, conn.Close())
}
