//go:build !windows

package cmdinternal

import (
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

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
			w := watchFD(t, fd)

			gotHost, l, err := parseInheritedListenerEntry(host + "=" + strconv.Itoa(fd))
			require.NoError(t, err)
			require.NotNil(t, l)
			t.Cleanup(func() { _ = l.Close() })
			require.Equal(t, host, gotHost)
			require.Equal(t, ln.Addr().String(), l.Addr().String())
			w.requireClosed(t)
		})
	}
}

func TestParseInheritedListenerEntry_NonSocketFDLeftOpen(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	fd := dupFD(t, r.Fd())
	expectFDLeftOpen(t, fd)

	_, l, err := parseInheritedListenerEntry("localhost:10800=" + strconv.Itoa(fd))
	require.ErrorContains(t, err, "not a socket")
	require.Nil(t, l)
}

func TestParseInheritedListenerEntry_NotOpenFDRejected(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	fd := dupFD(t, r.Fd())
	require.NoError(t, syscall.Close(fd))

	_, l, err := parseInheritedListenerEntry("localhost:10800=" + strconv.Itoa(fd))
	require.ErrorContains(t, err, "fstat")
	require.Nil(t, l)
}

func TestParseInheritedListenerEntry_NonListenerSocketClosedOnFailure(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = pc.Close() })
	f, err := pc.(*net.UDPConn).File()
	require.NoError(t, err)
	fd := dupFD(t, f.Fd())
	require.NoError(t, f.Close())
	w := watchFD(t, fd)

	_, l, err := parseInheritedListenerEntry("localhost:10800=" + strconv.Itoa(fd))
	require.ErrorContains(t, err, "wrap inherited listener")
	require.Nil(t, l)
	w.requireClosed(t)
}

func TestParseInheritedListenerEntry_NonCanonicalFDRejected(t *testing.T) {
	forms := map[string]func(fd int) string{
		"plus sign":    func(fd int) string { return "+" + strconv.Itoa(fd) },
		"leading zero": func(fd int) string { return "0" + strconv.Itoa(fd) },
		// Past int32 the OS would read this as the real fd, so it must not
		// reach any syscall.
		"aliases a real fd": func(fd int) string { return strconv.FormatInt(int64(fd)+1<<32, 10) },
	}
	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			fd := listenerDupFD(t)
			expectFDLeftOpen(t, fd)

			_, l, err := parseInheritedListenerEntry("localhost:10800=" + form(fd))
			require.ErrorContains(t, err, "invalid fd in --inherit-listener")
			require.Nil(t, l)
		})
	}
}

func listenerDupFD(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	f, err := ln.(*net.TCPListener).File()
	require.NoError(t, err)
	fd := dupFD(t, f.Fd())
	require.NoError(t, f.Close())
	return fd
}

func dupFD(t *testing.T, fd uintptr) int {
	t.Helper()
	d, err := syscall.Dup(int(fd))
	require.NoError(t, err)
	require.GreaterOrEqual(t, d, 3)
	return d
}

// watchedFD remembers what an fd pointed at before the parse, so a test never
// closes or trusts a number the OS has since handed to something else.
type watchedFD struct {
	fd int
	id string
}

func watchFD(t *testing.T, fd int) watchedFD {
	t.Helper()
	id, ok := fdIdentity(fd)
	require.True(t, ok, "fd %d is not open", fd)
	return watchedFD{fd: fd, id: id}
}

func fdIdentity(fd int) (string, bool) {
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) != nil {
		return "", false
	}
	return fmt.Sprintf("%o:%d:%d", st.Mode, st.Dev, st.Ino), true
}

func (w watchedFD) stillSame() bool {
	id, ok := fdIdentity(w.fd)
	return ok && id == w.id
}

// requireClosed closes a leaked fd before failing so one bad run cannot leave
// descriptors behind. A number that now names something else is not ours.
func (w watchedFD) requireClosed(t *testing.T) {
	t.Helper()
	if w.stillSame() {
		_ = syscall.Close(w.fd)
		t.Fatalf("fd %d is still open, expected the parser to have closed it", w.fd)
	}
}

// expectFDLeftOpen registers the check before the parse so it still runs when
// an assertion aborts the test. It polls across GC cycles because a leaked
// os.File would close the fd from its finalizer, not at the call.
func expectFDLeftOpen(t *testing.T, fd int) {
	t.Helper()
	w := watchFD(t, fd)
	t.Cleanup(func() {
		deadline := time.Now().Add(100 * time.Millisecond)
		for {
			runtime.GC()
			if !w.stillSame() {
				t.Errorf("fd %d was closed or replaced after the parse", fd)
				return
			}
			if time.Now().After(deadline) {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		_ = syscall.Close(fd)
	})
}
