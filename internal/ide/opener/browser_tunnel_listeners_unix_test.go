//go:build darwin || linux

package opener

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/devsy-org/devsy/internal/flags/names"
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

// listenerPlan is a set of port specs plus the loopback addresses they bind.
type listenerPlan struct {
	specs []string
	addrs []string
}

const listenerSetupAttempts = 5

// prepareOnFreePorts retries only when another process took a probed port
// between the probe and the bind.
func prepareOnFreePorts(
	t *testing.T,
	plan func(*testing.T) listenerPlan,
) (inheritedListenerSetup, listenerPlan) {
	t.Helper()
	for range listenerSetupAttempts {
		chosen := plan(t)
		setup, err := prepareInheritedListeners(chosen.specs)
		if err == nil {
			t.Cleanup(setup.Cleanup)
			return setup, chosen
		}
		require.ErrorIs(t, err, syscall.EADDRINUSE)
	}
	t.Fatal("could not bind probed loopback ports")
	return inheritedListenerSetup{}, listenerPlan{}
}

func singlePlan(t *testing.T) listenerPlan {
	addr := reserveLoopbackAddr(t)
	return listenerPlan{specs: []string{addr + ":80"}, addrs: []string{addr}}
}

func twoPlan(t *testing.T) listenerPlan {
	first := reserveLoopbackAddr(t)
	second := reserveLoopbackAddr(t)
	for second == first {
		second = reserveLoopbackAddr(t)
	}
	return listenerPlan{
		specs: []string{first + ":80", second + ":81"},
		addrs: []string{first, second},
	}
}

func rangePlan(t *testing.T) listenerPlan {
	first, second := reserveAdjacentListenerAddrs(t)
	_, firstPort, err := net.SplitHostPort(first)
	require.NoError(t, err)
	_, secondPort, err := net.SplitHostPort(second)
	require.NoError(t, err)
	spec := fmt.Sprintf("127.0.0.1:%s-%s:80-81", firstPort, secondPort)
	return listenerPlan{specs: []string{spec}, addrs: []string{first, second}}
}

func defaultHostPlan(t *testing.T) listenerPlan {
	_, port, err := net.SplitHostPort(reserveLoopbackAddr(t))
	require.NoError(t, err)
	return listenerPlan{specs: []string{port}}
}

func TestPrepareOnFreePortsRetriesWhenAProbedPortIsTaken(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = taken.Close() })
	attempts := 0
	setup, plan := prepareOnFreePorts(t, func(t *testing.T) listenerPlan {
		attempts++
		if attempts == 1 {
			return listenerPlan{specs: []string{taken.Addr().String() + ":80"}}
		}
		return singlePlan(t)
	})
	require.GreaterOrEqual(t, attempts, 2)
	require.Len(t, setup.Files, 1)
	require.Equal(t, []string{names.Flag(names.InheritListener), plan.addrs[0] + "=3"}, setup.Args)
}

func TestPrepareInheritedListenersSingle(t *testing.T) {
	setup, plan := prepareOnFreePorts(t, singlePlan)
	addr := plan.addrs[0]
	require.Len(t, setup.Files, 1)
	require.Equal(t, []string{names.Flag(names.InheritListener), addr + "=3"}, setup.Args)
	assertListenerOccupied(t, addr)
	setup.Cleanup()
	_, err := setup.Files[0].Stat()
	require.Error(t, err)
	assertListenerAvailable(t, addr)
}

func TestPrepareInheritedListenersOrder(t *testing.T) {
	setup, plan := prepareOnFreePorts(t, twoPlan)
	require.Len(t, setup.Files, 2)
	require.Equal(t, []string{
		names.Flag(names.InheritListener), plan.addrs[0] + "=3",
		names.Flag(names.InheritListener), plan.addrs[1] + "=4",
	}, setup.Args)
	assertFilesMatchListenerAddresses(t, setup, plan.addrs)
}

func TestPrepareInheritedListenersCleanupReleasesEveryListener(t *testing.T) {
	setup, plan := prepareOnFreePorts(t, twoPlan)
	setup.Cleanup()
	for _, file := range setup.Files {
		_, statErr := file.Stat()
		require.Error(t, statErr)
	}
	assertListenerAvailable(t, plan.addrs[0])
	assertListenerAvailable(t, plan.addrs[1])
}

func TestPrepareInheritedListenersRange(t *testing.T) {
	setup, plan := prepareOnFreePorts(t, rangePlan)
	mappings, err := nat.ParsePortSpec(plan.specs[0])
	require.NoError(t, err)
	require.Len(t, mappings, 2)
	for i, addr := range plan.addrs {
		_, port, splitErr := net.SplitHostPort(addr)
		require.NoError(t, splitErr)
		require.Equal(t, port, mappings[i].Binding.HostPort)
	}
	require.Len(t, setup.Files, 2)
	require.Equal(t, []string{
		names.Flag(names.InheritListener), plan.addrs[0] + "=3",
		names.Flag(names.InheritListener), plan.addrs[1] + "=4",
	}, setup.Args)
	assertFilesMatchListenerAddresses(t, setup, plan.addrs)
}

func TestPrepareInheritedListenersDefaultHostAndPort(t *testing.T) {
	setup, plan := prepareOnFreePorts(t, defaultHostPlan)
	port := plan.specs[0]
	mappings, err := nat.ParsePortSpec(port)
	require.NoError(t, err)
	require.Len(t, mappings, 1)
	require.Empty(t, mappings[0].Binding.HostIP)
	require.Empty(t, mappings[0].Binding.HostPort)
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

func TestPrepareInheritedListenersFallsBackForDynamicPort(t *testing.T) {
	for _, spec := range []string{"0:80", "0"} {
		t.Run(spec, func(t *testing.T) {
			setup, err := prepareInheritedListeners([]string{spec})
			require.ErrorContains(t, err, "inherited listeners require a fixed port")
			assertFailedListenerSetup(t, setup)

			fallback := prepareInheritedListenersOrFallback([]string{spec})
			assertFailedListenerSetup(t, fallback)
		})
	}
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
			second, wantPrefix := failing(t)
			first := reserveLoopbackAddr(t)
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
