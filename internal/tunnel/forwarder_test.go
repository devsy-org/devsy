package tunnel

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/netstat"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewPortAttributeResolver_ExactPort(t *testing.T) {
	attrs := map[string]config2.PortAttribute{
		"3000": {Label: "Web UI", Protocol: config2.ProtocolHTTPS},
	}
	resolver := NewPortAttributeResolver(attrs, nil)

	got := resolver("3000", "")
	assert.Equal(t, "Web UI", got.Label)
	assert.Equal(t, config2.ProtocolHTTPS, got.Protocol)
}

func TestNewPortAttributeResolver_RangePort(t *testing.T) {
	attrs := map[string]config2.PortAttribute{
		"8080-8090": {Label: "Dev servers"},
	}
	resolver := NewPortAttributeResolver(attrs, nil)

	got := resolver("8085", "")
	assert.Equal(t, "Dev servers", got.Label)
}

func TestNewPortAttributeResolver_FallbackToOther(t *testing.T) {
	fallback := &config2.PortAttribute{OnAutoForward: config2.AutoForwardIgnore}
	resolver := NewPortAttributeResolver(nil, fallback)

	got := resolver("9999", "")
	assert.Equal(t, config2.AutoForwardIgnore, got.OnAutoForward)
	assert.False(t, got.ShouldAutoForward())
}

func TestNewPortAttributeResolver_InvalidPort(t *testing.T) {
	attrs := map[string]config2.PortAttribute{
		"3000": {Label: "App"},
	}
	resolver := NewPortAttributeResolver(attrs, nil)

	got := resolver("notaport", "")
	assert.Equal(t, config2.PortAttribute{}, got)
}

func TestDiscoveredPortRulePrecedence(t *testing.T) {
	const pattern = `/api[.]js$`
	const service = "db:5432"
	resolve := NewPortAttributeResolver(map[string]config2.PortAttribute{
		"3000":      {Label: "exact"},
		"3100-3199": {Label: "range"},
		`^32..$`:    {Label: "numeric"},
		"[":         {Label: "invalid"},
		service:     {Label: "explicit service"},
		pattern:     {Label: "api", Protocol: config2.ProtocolHTTPS},
	}, &config2.PortAttribute{OnAutoForward: config2.AutoForwardIgnore})
	assert.Equal(t, "exact", resolve("3000", pattern).Label)
	assert.Equal(t, "range", resolve("3123", pattern).Label)
	assert.Equal(t, "numeric", resolve("3210", pattern).Label)
	assert.Equal(t, "api", resolve("4000", pattern).Label)
	assert.Equal(t, config2.ProtocolHTTPS, resolve("4000", pattern).Protocol)
	for _, key := range []string{"", "unknown", "3000", "3100-3199", "[", service} {
		assert.False(t, resolve("4000", key).ShouldAutoForward(), key)
	}
}

func TestForwarder_SkipsIgnoredPort(t *testing.T) {
	resolver := func(string, string) config2.PortAttribute {
		return config2.PortAttribute{OnAutoForward: config2.AutoForwardIgnore}
	}
	f := &forwarder{resolver: resolver}
	attr := f.resolveAttr("3000", "")
	assert.False(t, attr.ShouldAutoForward())
}

func TestForwarder_ResolveAttr_NilResolver(t *testing.T) {
	f := &forwarder{}
	attr := f.resolveAttr("3000", "")
	assert.Equal(t, config2.PortAttribute{}, attr)
	assert.True(t, attr.ShouldAutoForward())
}

func TestForwarder_RequireLocalPort_Available(t *testing.T) {
	attrs := map[string]config2.PortAttribute{
		"3000": {RequireLocalPort: true, Label: "App"},
	}
	resolver := NewPortAttributeResolver(attrs, nil)
	got := resolver("3000", "")
	assert.True(t, got.RequireLocalPort)
	assert.Equal(t, "App", got.Label)
}

func TestForwarder_Protocol_HTTPS(t *testing.T) {
	attrs := map[string]config2.PortAttribute{
		"443": {Protocol: config2.ProtocolHTTPS},
	}
	resolver := NewPortAttributeResolver(attrs, nil)
	got := resolver("443", "")
	assert.Equal(t, config2.ProtocolHTTPS, got.Protocol)
}

func TestForwarderRetriesOccupiedPortBeforeOpeningBrowser(t *testing.T) {
	opened := withFakeOpener(t)
	blocker := holdForwardPort(t)
	port := loopbackPort(blocker)
	f := newForwarder(nil, nil, func(string, string) config2.PortAttribute {
		return config2.PortAttribute{OnAutoForward: config2.AutoForwardOpenBrowserOnce}
	})
	t.Cleanup(f.close)

	err := f.Forward(port, netstat.PortForwardAttribute{})
	require.ErrorAs(t, err, new(*net.OpError))
	require.False(t, f.openedOnce[port])
	assertLoopbackListenerUsable(t, blocker)
	require.NoError(t, blocker.Close())

	require.NoError(t, f.Forward(port, netstat.PortForwardAttribute{}))
	assertPortHeld(t, port)
	require.Eventually(t, func() bool { return opened.Len() == 1 }, time.Second, time.Millisecond)
	assert.Equal(t, []string{"http://localhost:" + port}, opened.Snapshot())

	require.NoError(t, f.StopForward(port))
	require.NoError(t, f.Forward(port, netstat.PortForwardAttribute{}))
	assertPortHeld(t, port)
	assert.Never(t, func() bool { return opened.Len() > 1 }, 30*time.Millisecond, time.Millisecond)
	f.close()
	assertPortReleased(t, port)
	require.ErrorIs(t, f.Forward(port, netstat.PortForwardAttribute{}), context.Canceled)
}

func TestForwarder_Forward_NotifyAction_DoesNotTriggerOpen(t *testing.T) {
	opened := withFakeOpener(t)
	resolver := func(string, string) config2.PortAttribute {
		return config2.PortAttribute{OnAutoForward: config2.AutoForwardNotify}
	}
	f := newForwarder(nil, nil, resolver)
	t.Cleanup(f.close)
	blocker := holdForwardPort(t)
	port := loopbackPort(blocker)
	require.NoError(t, blocker.Close())

	require.NoError(t, f.Forward(port, netstat.PortForwardAttribute{}))

	assert.Never(t, func() bool { return opened.Len() > 0 }, 30*time.Millisecond, time.Millisecond)
}

func holdForwardPort(t *testing.T) *net.TCPListener {
	t.Helper()
	listener, err := net.Listen(tcp, "localhost:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	return listener.(*net.TCPListener)
}

func loopbackPort(listener *net.TCPListener) string {
	return strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
}

func assertLoopbackListenerUsable(t *testing.T, listener *net.TCPListener) {
	t.Helper()
	dialer := net.Dialer{Timeout: time.Second}
	client, err := dialer.DialContext(t.Context(), tcp, listener.Addr().String())
	require.NoError(t, err)
	defer func() { _ = client.Close() }()
	require.NoError(t, listener.SetDeadline(time.Now().Add(time.Second)))
	accepted, err := listener.Accept()
	require.NoError(t, err)
	require.NoError(t, accepted.Close())
}

func assertPortHeld(t *testing.T, port string) {
	t.Helper()
	listener, err := net.Listen(tcp, net.JoinHostPort("localhost", port))
	if err == nil {
		_ = listener.Close()
	}
	require.ErrorAs(t, err, new(*net.OpError))
}

func assertPortReleased(t *testing.T, port string) {
	t.Helper()
	require.Eventually(t, func() bool {
		listener, err := net.Listen(tcp, net.JoinHostPort("localhost", port))
		if err != nil {
			return false
		}
		_ = listener.Close()
		return true
	}, time.Second, time.Millisecond)
}
