//go:build darwin || linux

package opener

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/flags/names"
	"github.com/docker/go-connections/nat"
	"github.com/stretchr/testify/require"
)

func TestPrepareInheritedListenersEmpty(t *testing.T) {
	for _, ports := range [][]string{nil, {}} {
		setup, err := prepareInheritedListeners(ports)
		require.NoError(t, err)
		require.Nil(t, setup.Files)
		require.Nil(t, setup.Args)
		require.NotNil(t, setup.Cleanup)
		require.NotPanics(t, setup.Cleanup)
	}
}

func TestPrepareInheritedListenersSingle(t *testing.T) {
	addr := reserveLoopbackAddr(t)
	setup, err := prepareInheritedListeners([]string{addr + ":80"})
	require.NoError(t, err)
	t.Cleanup(setup.Cleanup)
	require.Len(t, setup.Files, 1)
	require.Equal(t, []string{names.Flag(names.InheritListener), addr + "=3"}, setup.Args)
	assertListenerOccupied(t, addr)
	setup.Cleanup()
	_, err = setup.Files[0].Stat()
	require.Error(t, err)
	assertListenerAvailable(t, addr)
}

func TestPrepareInheritedListenersOrder(t *testing.T) {
	first := reserveLoopbackAddr(t)
	second := reserveLoopbackAddr(t)
	for second == first {
		second = reserveLoopbackAddr(t)
	}
	setup, err := prepareInheritedListeners([]string{first + ":80", second + ":81"})
	require.NoError(t, err)
	t.Cleanup(setup.Cleanup)
	require.Len(t, setup.Files, 2)
	require.Equal(t, []string{
		names.Flag(names.InheritListener), first + "=3",
		names.Flag(names.InheritListener), second + "=4",
	}, setup.Args)
	assertFilesMatchListenerAddresses(t, setup, []string{first, second})
}

func TestPrepareInheritedListenersCleanupReleasesEveryListener(t *testing.T) {
	first := reserveLoopbackAddr(t)
	second := reserveLoopbackAddr(t)
	for second == first {
		second = reserveLoopbackAddr(t)
	}
	setup, err := prepareInheritedListeners([]string{first + ":80", second + ":81"})
	require.NoError(t, err)
	t.Cleanup(setup.Cleanup)
	setup.Cleanup()
	for _, file := range setup.Files {
		_, statErr := file.Stat()
		require.Error(t, statErr)
	}
	assertListenerAvailable(t, first)
	assertListenerAvailable(t, second)
}

func TestPrepareInheritedListenersRange(t *testing.T) {
	first, second := reserveAdjacentListenerAddrs(t)
	_, firstPort, err := net.SplitHostPort(first)
	require.NoError(t, err)
	_, secondPort, err := net.SplitHostPort(second)
	require.NoError(t, err)
	spec := fmt.Sprintf("127.0.0.1:%s-%s:80-81", firstPort, secondPort)
	mappings, err := nat.ParsePortSpec(spec)
	require.NoError(t, err)
	require.Len(t, mappings, 2)
	require.Equal(t, firstPort, mappings[0].Binding.HostPort)
	require.Equal(t, secondPort, mappings[1].Binding.HostPort)
	setup, err := prepareInheritedListeners([]string{spec})
	require.NoError(t, err)
	t.Cleanup(setup.Cleanup)
	require.Len(t, setup.Files, 2)
	require.Equal(t, []string{
		names.Flag(names.InheritListener), first + "=3",
		names.Flag(names.InheritListener), second + "=4",
	}, setup.Args)
	assertFilesMatchListenerAddresses(t, setup, []string{first, second})
}

func TestPrepareInheritedListenersDefaultHostAndPort(t *testing.T) {
	addr := reserveLoopbackAddr(t)
	_, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	mappings, err := nat.ParsePortSpec(port)
	require.NoError(t, err)
	require.Len(t, mappings, 1)
	require.Empty(t, mappings[0].Binding.HostIP)
	require.Empty(t, mappings[0].Binding.HostPort)
	setup, err := prepareInheritedListeners([]string{port})
	require.NoError(t, err)
	t.Cleanup(setup.Cleanup)
	require.Len(t, setup.Files, 1)
	require.Equal(
		t,
		[]string{names.Flag(names.InheritListener), "localhost:" + port + "=3"},
		setup.Args,
	)
}

func TestPrepareInheritedListenersParseFailure(t *testing.T) {
	setup, err := prepareInheritedListeners([]string{"not-a-port"})
	require.Error(t, err)
	require.True(t, strings.HasPrefix(err.Error(), `parse port "not-a-port": `), err)
	assertFailedListenerSetup(t, setup)
}

func TestPrepareInheritedListenersRollback(t *testing.T) {
	cases := map[string]func(t *testing.T) (spec, wantPrefix string){
		"bind failure": func(t *testing.T) (string, string) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = listener.Close() })
			addr := listener.Addr().String()
			return addr + ":81", "listen on " + addr + ": "
		},
		"parse failure": func(*testing.T) (string, string) {
			return "not-a-port", `parse port "not-a-port": `
		},
	}
	for name, failing := range cases {
		t.Run(name, func(t *testing.T) {
			first := reserveLoopbackAddr(t)
			second, wantPrefix := failing(t)
			setup, err := prepareInheritedListeners([]string{first + ":80", second})
			require.Error(t, err)
			require.True(t, strings.HasPrefix(err.Error(), wantPrefix), err)
			assertFailedListenerSetup(t, setup)
			assertListenerAvailable(t, first)
		})
	}
}

func TestBindInheritedListener(t *testing.T) {
	addr := reserveLoopbackAddr(t)
	mappings, err := nat.ParsePortSpec(addr + ":80")
	require.NoError(t, err)
	require.Len(t, mappings, 1)
	h, hostAddr, err := bindInheritedListener(mappings[0])
	require.NoError(t, err)
	require.NotNil(t, h.l)
	require.NotNil(t, h.f)
	t.Cleanup(func() { _ = h.f.Close(); _ = h.l.Close() })
	require.Equal(t, addr, hostAddr)
	assertListenerOccupied(t, addr)
	failed, failedAddr, err := bindInheritedListener(mappings[0])
	require.Error(t, err)
	require.True(t, strings.HasPrefix(err.Error(), "listen on "+addr+": "), err)
	require.Equal(t, addr, failedAddr)
	require.Nil(t, failed.l)
	require.Nil(t, failed.f)
}

func assertFailedListenerSetup(t *testing.T, setup inheritedListenerSetup) {
	t.Helper()
	require.Nil(t, setup.Files)
	require.Nil(t, setup.Args)
	require.NotNil(t, setup.Cleanup)
	require.NotPanics(t, setup.Cleanup)
}

func assertListenerOccupied(t *testing.T, addr string) {
	t.Helper()
	listener, err := net.Listen("tcp", addr)
	if err == nil {
		t.Cleanup(func() { _ = listener.Close() })
	}
	require.Error(t, err)
}

func assertListenerAvailable(t *testing.T, addr string) {
	t.Helper()
	listener, err := net.Listen("tcp", addr)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
}

func assertFilesMatchListenerAddresses(
	t *testing.T,
	setup inheritedListenerSetup,
	addresses []string,
) {
	t.Helper()
	for i, file := range setup.Files {
		listener, err := net.FileListener(file)
		require.NoError(t, err)
		t.Cleanup(func() { _ = listener.Close() })
		require.Equal(t, addresses[i], listener.Addr().String())
	}
}

func reserveAdjacentListenerAddrs(t *testing.T) (string, string) {
	t.Helper()
	for range 100 {
		first := reserveLoopbackAddr(t)
		_, port, err := net.SplitHostPort(first)
		require.NoError(t, err)
		number, err := strconv.Atoi(port)
		require.NoError(t, err)
		if number == 65535 {
			continue
		}
		second := net.JoinHostPort("127.0.0.1", strconv.Itoa(number+1))
		listener, err := net.Listen("tcp", second)
		if err == nil {
			require.NoError(t, listener.Close())
			return first, second
		}
	}
	t.Fatal("could not find adjacent free loopback ports")
	return "", ""
}
