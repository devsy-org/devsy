//go:build !windows

package cmdinternal

import (
	"net"
	"strconv"
	"syscall"
	"testing"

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

func TestParseInheritedListeners_TwoListeners(t *testing.T) {
	a, b := newTestListenerFD(t), newTestListenerFD(t)
	labelB := "localhost:" + b.port

	got, err := parseInheritedListeners([]string{a.entry(), b.entryAs(labelB)})
	require.NoError(t, err)
	closeOnCleanup(t, got)

	require.Len(t, got, 2)
	require.Equal(t, a.addr, got[a.addr].Addr().String())
	require.Equal(t, b.addr, got[labelB].Addr().String())
}

func TestParseInheritedListeners_DuplicateHostConsumesBothFDs(t *testing.T) {
	a, b := newTestListenerFD(t), newTestListenerFD(t)

	got, err := parseInheritedListeners([]string{a.entry(), b.entryAs(a.addr)})
	require.ErrorContains(t, err, "duplicate --inherit-listener for "+a.addr)
	require.Nil(t, got)
	a.watch.requireClosed(t)
	b.watch.requireClosed(t)
}

func TestParseInheritedListeners_DuplicateFDFailsAtSecondEntry(t *testing.T) {
	a := newTestListenerFD(t)

	got, err := parseInheritedListeners([]string{a.entry(), a.entryAs("localhost:" + a.port)})
	require.ErrorContains(t, err, "fstat")
	require.Nil(t, got)
	a.watch.requireClosed(t)
}

// The dup made for the first entry takes the lowest free fd number. A later
// entry naming that number adopts, then closes, the first entry's listener.
func TestParseInheritedListeners_RecycledNumberIsAdopted(t *testing.T) {
	a := newTestListenerFD(t)
	probe := dupFD(t, uintptr(a.fd))
	require.NoError(t, syscall.Close(probe))
	labelB := "localhost:" + a.port

	got, err := parseInheritedListeners([]string{
		a.entry(),
		labelB + "=" + strconv.Itoa(probe),
	})
	require.NoError(t, err)
	closeOnCleanup(t, got)
	require.Len(t, got, 2)
}

func TestParseInheritedListeners_ConnectedSocketIsAccepted(t *testing.T) {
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

	got, err := parseInheritedListeners([]string{conn.entry()})
	require.NoError(t, err)
	closeOnCleanup(t, got)
	require.Len(t, got, 1)
	conn.watch.requireClosed(t)
}
