//go:build !windows

package docker

import (
	"net/netip"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/probe"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/stretchr/testify/require"
)

func TestRealEgressProbeContainerAndWorkspacePolicy(t *testing.T) {
	image := realSidecarImage(t)
	h := newRealDocker(t)
	p := h.egressProvider(t, nil)
	spec := h.egressSession(t, p, realPool(t), image)
	n := realSessionNetwork(t, h, spec)
	subnet, err := n.ipv4Subnet(true)
	require.NoError(t, err)
	addr := subnet.prefix.Addr().Next().Next()
	net := workspaceNetwork{id: n.ID, addr: addr, info: n}
	req, err := probe.Request(sidecarBinary, netip.AddrPortFrom(addr, proxyPort))
	require.NoError(t, err)
	probeSpec := spec
	probeSpec.Image = image
	ctx := t.Context()
	result, err := p.runProbeContainer(ctx, probeSpec, net, req)
	require.NoError(t, err)
	report, err := probe.Parse(result)
	require.NoError(t, err)
	// This daemon-independent smoke test intentionally omits the proxy listener.
	verdict := probe.Judge(report, probe.Host{})
	require.Equal(t, probe.Failed, verdict.Status)
	require.Contains(t, verdict.FailedChecks, probe.ProxyTCP)
	listed, err := p.List(ctx, spec.Pool)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, kindNetwork, listed[0].Kind)
	workspace, err := p.createVerifiedWorkspace(ctx, spec, net)
	require.NoError(t, err)
	require.ErrorIs(t, p.requireRunning(ctx, workspace.id), provider.ErrNotRunning)
	require.NoError(t, p.Reclaim(ctx, spec.Pool, spec.Session))
	h.requireClean(t)
}
