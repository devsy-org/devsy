//go:build !windows

package cmdinternal

import (
	"net"
	"os"
	"strconv"
	"strings"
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
			requireFDClosed(t, fd)
		})
	}
}

func TestParseInheritedListenerEntry_NonSocketFDClosedOnFailure(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	fd := dupFD(t, r.Fd())

	_, l, err := parseInheritedListenerEntry("localhost:10800=" + strconv.Itoa(fd))
	require.ErrorContains(t, err, "wrap inherited listener")
	require.Nil(t, l)
	requireFDClosed(t, fd)
}

func TestParseInheritedListenerEntry_NonListenerSocketClosedOnFailure(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = pc.Close() })
	f, err := pc.(*net.UDPConn).File()
	require.NoError(t, err)
	fd := dupFD(t, f.Fd())
	require.NoError(t, f.Close())

	_, l, err := parseInheritedListenerEntry("localhost:10800=" + strconv.Itoa(fd))
	require.ErrorContains(t, err, "wrap inherited listener")
	require.Nil(t, l)
	requireFDClosed(t, fd)
}

func TestParseInheritedListenerEntry_NonCanonicalFDAccepted(t *testing.T) {
	for name, format := range map[string]string{"plus sign": "+%d", "leading zero": "0%d"} {
		t.Run(name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = ln.Close() })
			f, err := ln.(*net.TCPListener).File()
			require.NoError(t, err)
			fd := dupFD(t, f.Fd())
			require.NoError(t, f.Close())

			_, l, err := parseInheritedListenerEntry("localhost:10800=" + fmtFD(format, fd))
			require.NoError(t, err)
			require.NotNil(t, l)
			t.Cleanup(func() { _ = l.Close() })
			requireFDClosed(t, fd)
		})
	}
}

func fmtFD(format string, fd int) string {
	return strings.Replace(format, "%d", strconv.Itoa(fd), 1)
}

func dupFD(t *testing.T, fd uintptr) int {
	t.Helper()
	d, err := syscall.Dup(int(fd))
	require.NoError(t, err)
	require.GreaterOrEqual(t, d, 3)
	return d
}

func fdIsOpen(fd int) bool {
	var st syscall.Stat_t
	return syscall.Fstat(fd, &st) == nil
}

// requireFDClosed closes a leaked fd before failing so one bad run cannot
// leave descriptors behind for later tests.
func requireFDClosed(t *testing.T, fd int) {
	t.Helper()
	if fdIsOpen(fd) {
		_ = syscall.Close(fd)
		t.Fatalf("fd %d is still open, expected the parser to have closed it", fd)
	}
}
