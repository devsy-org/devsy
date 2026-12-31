package tunnel

import (
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/netstat"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func TestConfigPortAttributePrefersTheDeclaredKey(t *testing.T) {
	merged := &config2.MergedDevContainerConfig{}
	merged.PortsAttributes = map[string]config2.PortAttribute{
		"db:5432":   {Label: "database"},
		"3000-3010": {Label: "web"},
	}
	merged.OtherPortsAttributes = &config2.PortAttribute{Label: "other"}

	assert.Equal(t, "database", configPortAttribute(merged, "db:5432", 5432).Label)
	assert.Equal(t, "web", configPortAttribute(merged, "3001", 3001).Label)
	assert.Equal(t, "other", configPortAttribute(merged, "9000", 9000).Label)
}

func TestConfigPortBindFailureDoesNotOpenBrowser(t *testing.T) {
	opened := withFakeOpener(t)
	blocker := holdForwardPort(t)
	port := loopbackPort(blocker)
	forward := configPort{
		spec:   net.JoinHostPort("db", port),
		local:  port,
		remote: net.JoinHostPort("db", port),
		attr: config2.PortAttribute{
			RequireLocalPort: true,
			OnAutoForward:    config2.AutoForwardOpenBrowser,
			Protocol:         config2.ProtocolHTTPS,
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	err := startConfigPortForward(ctx, nil, forward)
	require.ErrorContains(t, err, "required local port "+port+" unavailable")
	require.ErrorAs(t, err, new(*net.OpError))
	assert.Never(t, func() bool { return opened.Len() > 0 }, 30*time.Millisecond, time.Millisecond)
	assertLoopbackListenerUsable(t, blocker)
	require.NoError(t, blocker.Close())

	require.NoError(t, startConfigPortForward(ctx, nil, forward))
	assertPortHeld(t, port)
	require.Eventually(t, func() bool { return opened.Len() == 1 }, time.Second, time.Millisecond)
	assert.Equal(t, []string{"https://localhost:" + port}, opened.Snapshot())

	cancel()
	assertPortReleased(t, port)
	require.ErrorIs(t, startConfigPortForward(ctx, nil, forward), context.Canceled)
}

func TestFailedNamedConfigPortDoesNotFallBackToLocalhost(t *testing.T) {
	namedBlocker := holdForwardPort(t)
	numericBlocker := holdForwardPort(t)
	namedPort, numericPort := loopbackPort(namedBlocker), loopbackPort(numericBlocker)
	merged := &config2.MergedDevContainerConfig{}
	merged.ForwardPorts = []string{net.JoinHostPort("db", namedPort), numericPort}
	result := &config2.Result{MergedConfig: merged}
	excluded := forwardConfigPorts(t.Context(), portForwardParams{}, result)

	require.NoError(t, namedBlocker.Close())
	require.NoError(t, numericBlocker.Close())
	f := newForwarder(nil, excluded, nil)
	t.Cleanup(f.close)
	require.NoError(t, f.Forward(namedPort, netstat.PortForwardAttribute{}))
	assertPortReleased(t, namedPort)
	require.NoError(t, f.Forward(numericPort, netstat.PortForwardAttribute{}))
	assertPortHeld(t, numericPort)
}

func TestConfigPortForwardsToNamedService(t *testing.T) {
	blocker := holdForwardPort(t)
	port := loopbackPort(blocker)
	require.NoError(t, blocker.Close())
	spec := net.JoinHostPort("db", port)
	merged := &config2.MergedDevContainerConfig{}
	merged.ForwardPorts = []string{spec}
	client := newServicesTestSSH(t, serveForwardDestination)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	excluded := forwardConfigPorts(ctx, portForwardParams{containerClient: client}, &config2.Result{
		MergedConfig: merged,
	})
	f := newForwarder(client, excluded, nil)
	t.Cleanup(f.close)
	require.NoError(t, f.Forward(port, netstat.PortForwardAttribute{}))
	response := sendAndReceive(t, net.JoinHostPort("localhost", port), nil)
	assert.Equal(t, spec, string(response))

	cancel()
	assertPortReleased(t, port)
}

func serveForwardDestination(conn net.Conn, config *ssh.ServerConfig) {
	defer func() { _ = conn.Close() }()
	_, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for incoming := range channels {
		respondWithForwardDestination(incoming)
	}
}

func respondWithForwardDestination(incoming ssh.NewChannel) {
	var destination struct {
		Host       string
		Port       uint32
		OriginHost string
		OriginPort uint32
	}
	if incoming.ChannelType() != "direct-tcpip" ||
		ssh.Unmarshal(incoming.ExtraData(), &destination) != nil {
		_ = incoming.Reject(ssh.UnknownChannelType, "expected a TCP forwarding request")
		return
	}
	channel, requests, err := incoming.Accept()
	if err != nil {
		return
	}
	defer func() { _ = channel.Close() }()
	go ssh.DiscardRequests(requests)
	address := net.JoinHostPort(destination.Host, strconv.Itoa(int(destination.Port)))
	_, _ = io.WriteString(channel, address)
}
