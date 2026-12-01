//go:build !windows

package cmdinternal

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// testListenerFD is a loopback listener plus a duplicated fd for it, the way a
// parent hands a listener to the helper.
type testListenerFD struct {
	fd    int
	addr  string
	port  string
	watch watchedFD
}

func newTestListenerFD(t *testing.T) testListenerFD {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	f, err := ln.(*net.TCPListener).File()
	require.NoError(t, err)
	fd := dupFD(t, f.Fd())
	require.NoError(t, f.Close())
	return newTestFD(t, fd, ln.Addr().String())
}

func newTestFD(t *testing.T, fd int, addr string) testListenerFD {
	t.Helper()
	_, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	return testListenerFD{fd: fd, addr: addr, port: port, watch: watchFD(t, fd)}
}

func (l testListenerFD) entry() string { return l.entryAs(l.addr) }

func (l testListenerFD) entryAs(label string) string {
	return label + "=" + strconv.Itoa(l.fd)
}

func closeOnCleanup(t *testing.T, m map[string]net.Listener) {
	t.Helper()
	t.Cleanup(func() { closeAllListeners(m) })
}

func TestParseInheritedListeners_Valid(t *testing.T) {
	for _, host := range []string{"127.0.0.1", inheritedLoopbackHost} {
		t.Run(host, func(t *testing.T) {
			l := newTestListenerFD(t)
			label := host + ":" + l.port

			got, err := parseInheritedListeners([]string{l.entryAs(label)})
			require.NoError(t, err)
			closeOnCleanup(t, got)
			require.Len(t, got, 1)
			require.Equal(t, l.addr, got[label].Addr().String())
			l.watch.requireClosed(t)
		})
	}
}

func TestParseInheritedListeners_TwoListeners(t *testing.T) {
	a, b := newTestListenerFD(t), newTestListenerFD(t)
	labelB := "localhost:" + b.port

	got, err := parseInheritedListeners([]string{a.entry(), b.entryAs(labelB)})
	require.NoError(t, err)
	closeOnCleanup(t, got)

	require.Len(t, got, 2)
	require.Equal(t, a.addr, got[a.addr].Addr().String())
	require.Equal(t, b.addr, got[labelB].Addr().String())
	a.watch.requireClosed(t)
	b.watch.requireClosed(t)
}

func TestParseInheritedListeners_DuplicateHostLeavesFDsOpen(t *testing.T) {
	a, b := newTestListenerFD(t), newTestListenerFD(t)
	expectFDLeftOpen(t, a.fd)
	expectFDLeftOpen(t, b.fd)

	got, err := parseInheritedListeners([]string{a.entry(), b.entryAs(a.addr)})
	require.ErrorContains(t, err, "duplicate --inherit-listener for "+a.addr)
	require.Nil(t, got)
}

func TestParseInheritedListeners_DuplicateFDLeavesFDOpen(t *testing.T) {
	a := newTestListenerFD(t)
	expectFDLeftOpen(t, a.fd)

	got, err := parseInheritedListeners([]string{a.entry(), a.entryAs("localhost:" + a.port)})
	require.ErrorContains(t, err, "duplicate fd")
	require.Nil(t, got)
}

// A dup takes the lowest free fd number. An entry naming a number that is not
// open when the parse starts must be refused, not matched to a dup made for an
// earlier entry.
func TestParseInheritedListeners_NumberNotOpenAtStartIsRefused(t *testing.T) {
	a := newTestListenerFD(t)
	expectFDLeftOpen(t, a.fd)
	probe := dupFD(t, uintptr(a.fd))
	require.NoError(t, syscall.Close(probe))

	got, err := parseInheritedListeners([]string{
		a.entry(),
		"localhost:" + a.port + "=" + strconv.Itoa(probe),
	})
	require.ErrorContains(t, err, "fstat")
	require.Nil(t, got)
}

func TestParseInheritedListeners_BadLabelPrecedesFDInspection(t *testing.T) {
	l, other := newTestListenerFD(t), newTestListenerFD(t)
	require.NoError(t, syscall.Close(l.fd))
	expectFDLeftOpen(t, other.fd)

	got, err := parseInheritedListeners([]string{l.entry(), other.entryAs("localhost:08080")})
	require.ErrorContains(t, err, "label port")
	require.Nil(t, got)
}

func TestWrapInheritedListeners_LaterCopyFails(t *testing.T) {
	a, b := newTestListenerFD(t), newTestListenerFD(t)
	specs, err := parseInheritedEntries([]string{a.entry(), b.entry()})
	require.NoError(t, err)
	injected := errors.New("injected copy failure")
	var first net.Listener
	calls := 0
	got, err := wrapInheritedListeners(specs, func(f *os.File) (net.Listener, error) {
		calls++
		if calls == 1 {
			l, copyErr := net.FileListener(f)
			if copyErr == nil {
				first = l
				t.Cleanup(func() { _ = l.Close() })
			}
			return l, copyErr
		}
		assertOriginalFDsOpen(t, a, b)
		return nil, injected
	})
	require.ErrorIs(t, err, injected)
	require.Nil(t, got)
	require.Equal(t, 2, calls)
	a.watch.requireClosed(t)
	b.watch.requireClosed(t)
	tcp, ok := first.(*net.TCPListener)
	require.True(t, ok)
	require.ErrorIs(t, tcp.SetDeadline(time.Time{}), net.ErrClosed)
}

func assertOriginalFDsOpen(t *testing.T, a, b testListenerFD) {
	t.Helper()
	require.True(t, a.watch.stillSame(), "first original must remain open")
	require.True(t, b.watch.stillSame(), "second original must remain open")
}

func TestParseInheritedListeners_BadLaterEntryLeavesEarlierFDOpen(t *testing.T) {
	a := newTestListenerFD(t)
	expectFDLeftOpen(t, a.fd)
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	pipeFD := dupFD(t, r.Fd())
	expectFDLeftOpen(t, pipeFD)

	got, err := parseInheritedListeners([]string{
		a.entry(),
		"localhost:1=" + strconv.Itoa(pipeFD),
	})
	require.ErrorContains(t, err, "not a socket")
	require.Nil(t, got)
}

func TestParseInheritedListeners_ConnectedSocketRefused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	c, err := net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	f, err := c.(*net.TCPConn).File()
	require.NoError(t, err)
	fd := dupFD(t, f.Fd())
	require.NoError(t, f.Close())
	conn := newTestFD(t, fd, c.LocalAddr().String())
	expectFDLeftOpen(t, conn.fd)

	got, err := parseInheritedListeners([]string{conn.entry()})
	require.ErrorContains(t, err, "not a listening socket")
	require.Nil(t, got)
}

func TestParseInheritedListeners_UnixListenerRefused(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "w2l")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	f, err := ln.(*net.UnixListener).File()
	require.NoError(t, err)
	fd := dupFD(t, f.Fd())
	require.NoError(t, f.Close())
	expectFDLeftOpen(t, fd)

	got, err := parseInheritedListeners([]string{"localhost:1=" + strconv.Itoa(fd)})
	require.ErrorContains(t, err, "not a TCP/IP socket")
	require.Nil(t, got)
}

func TestParseInheritedListeners_LabelMismatchLeavesFDOpen(t *testing.T) {
	cases := map[string]struct {
		label func(port string) string
		want  string
	}{
		"other port": {func(string) string { return "127.0.0.1:1" }, "does not match the label"},
		"other address": {
			func(p string) string { return "127.0.0.2:" + p },
			"does not match the label",
		},
		"host name": {
			func(p string) string { return "example.test:" + p },
			"not an IP address or localhost",
		},
		"no port": {func(string) string { return inheritedLoopbackHost }, "label is not host:port"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			l := newTestListenerFD(t)
			expectFDLeftOpen(t, l.fd)

			got, err := parseInheritedListeners([]string{l.entryAs(tc.label(l.port))})
			require.ErrorContains(t, err, tc.want)
			require.Nil(t, got)
		})
	}
}
