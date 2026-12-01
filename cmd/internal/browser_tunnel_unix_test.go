//go:build !windows

package cmdinternal

import (
	"net"
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseInheritedListenerEntry_Valid(t *testing.T) {
	for _, host := range []string{"localhost:10800", "x=y"} {
		t.Run(host, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = ln.Close() })

			f, err := ln.(*net.TCPListener).File()
			require.NoError(t, err)
			fd, err := syscall.Dup(int(f.Fd()))
			require.NoError(t, f.Close())
			require.NoError(t, err)
			require.GreaterOrEqual(t, fd, 3)

			gotHost, l, err := parseInheritedListenerEntry(host + "=" + strconv.Itoa(fd))
			require.NoError(t, err)
			require.NotNil(t, l)
			t.Cleanup(func() { _ = l.Close() })
			require.Equal(t, host, gotHost)
			require.Equal(t, ln.Addr().String(), l.Addr().String())
		})
	}
}
