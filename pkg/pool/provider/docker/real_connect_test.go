//go:build !windows

package docker

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/egress"
	"github.com/devsy-org/devsy/pkg/pool/poolconfig"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/stretchr/testify/require"
)

const (
	connectHost = "allowed.pool.test"
	refusedHost = "refused.pool.test"
	curlImage   = "curlimages/curl:8.12.1"
)

func TestRealEgressConnect(t *testing.T) {
	image := realSidecarImage(t)
	if !(&realDocker{}).nativeLinux(t) {
		require.NotEqual(t, "1", os.Getenv(requireNative), "native Linux Docker daemon required")
		t.Skip("the native Linux daemon is required for the events socket")
	}
	h := newRealDocker(t)
	origin := startConnectOrigin(t)
	events := newRealEventServer(t)
	p := h.egressProvider(t, events.waitReady)
	p.docker = connectRunner{Runner: p.docker, origin: origin.address.Addr()}
	spec := h.egressSession(t, p, realPool(t), image)
	persisted := newRealBlockAudit(t, spec)
	events.audit = persisted.rec
	spec.Image = h.buildBlockWorkspace(t, spec.Session)
	spec.Egress.Config.Egress.Allow = origin.allowRules()
	ln, release := realEgressSocket(t, spec)
	stop := events.serve(t, ln)
	ctx := t.Context()
	require.NoError(t, p.Spawn(ctx, spec))
	h.assertStoppedSidecar(t, p, spec)
	h.assertBridgeIsReused(t, p, spec)
	var verdicts []provider.PolicyVerdict
	require.NoError(t, p.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{
		Policy: func(_ context.Context, v provider.PolicyVerdict) error {
			verdicts = append(verdicts, v)
			return nil
		},
	}))
	require.Equal(t, []provider.PolicyVerdict{{Result: provider.PolicyOK}}, verdicts)
	workspace := h.assertConnectTopology(t, p, spec)
	h.assertConnectTraffic(t, workspace, events, origin)
	persisted.assertConnect(t, spec.Session, int(origin.address.Port()))
	proof := realBlockWorkspace{h: h, name: workspace}
	proof.assertBlocks(t, realBlockChecks{
		control: h.blockControl(t, spec.Image, origin.address.Addr()),
		hostIP:  origin.address.Addr(),
		events:  events,
		audit:   persisted,
		session: spec.Session,
	})
	stop()
	release()
	restarted := newLocked(&onceRunner{h: h}, WithStateDir(p.stateDir), WithLockDir(p.lockDir))
	require.NoError(t, restarted.Reclaim(ctx, spec.Pool, spec.Session))
	require.NoDirExists(t, filepath.Dir(spec.Egress.EventsSocket))
	h.requireClean(t)
}

func (h *realDocker) assertBridgeIsReused(t *testing.T, p *Provider, spec provider.Spec) {
	t.Helper()
	ctx := t.Context()
	first, err := p.findBridge(ctx, spec.Pool)
	require.NoError(t, err)
	require.Equal(t, "false", first.Options[optICC])
	other := h.egressSession(t, p, spec.Pool, spec.Egress.Image)
	ln, release := realEgressSocket(t, other)
	require.NoError(t, p.Spawn(ctx, other))
	bridge, err := p.findBridge(ctx, spec.Pool)
	require.NoError(t, err)
	require.Equal(t, first.ID, bridge.ID)
	closeTestSocket(t, ln)
	release()
	require.NoError(t, p.Reclaim(ctx, other.Pool, other.Session))
	bridge, err = p.findBridge(ctx, spec.Pool)
	require.NoError(t, err)
	require.Equal(t, first.ID, bridge.ID)
}

func (h *realDocker) assertConnectTopology(t *testing.T, p *Provider, spec provider.Spec) string {
	t.Helper()
	workspace := resourcePrefix + spec.Session + "-workspace"
	posture := h.must(
		t,
		nounContainer,
		verbInspect,
		flagFormat,
		"{{len .NetworkSettings.Networks}} {{.HostConfig.CapDrop}} {{.HostConfig.SecurityOpt}} {{len .Mounts}}",
		"--",
		workspace,
	)
	// Engines differ on whether the dropped capability carries the CAP_ prefix.
	require.Equal(t, "1 [NET_RAW] [no-new-privileges] 0", strings.ReplaceAll(posture, "CAP_", ""))
	require.Equal(t, "2", h.must(t, kindNetwork, verbInspect, flagFormat,
		"{{len .Containers}}", "--", resourcePrefix+spec.Session))
	routes := h.must(t, nounContainer, "exec", "--", workspace, "ip", "route")
	require.NotContains(t, routes, "default", "workspace must have no default route")
	h.assertExternalLookupFails(t, workspace)
	h.assertDNSLeakProbeFails(t, workspace)
	state := h.workspaceState(t, spec.Session)
	require.True(t, state.Running)
	require.NoError(t, p.Start(t.Context(), spec.Pool, spec.Session, testStartOptions))
	require.Equal(t, state, h.workspaceState(t, spec.Session))
	return workspace
}

func (h *realDocker) assertConnectTraffic(
	t *testing.T,
	workspace string,
	ev *realEvents,
	origin connectOrigin,
) {
	t.Helper()
	port := origin.address.Port()
	url := fmt.Sprintf("https://%s:%d/proof", connectHost, port)
	out := h.must(
		t,
		nounContainer,
		"exec",
		"--",
		workspace,
		"curl",
		"--silent",
		"--show-error",
		"--fail",
		"--insecure",
		"--max-time",
		"15",
		"--data",
		"upload-proof",
		url,
	)
	require.Equal(t, "reply:upload-proof", out)
	// The protocol orders the socket write, not the recorder's receipt.
	require.Eventually(
		t,
		func() bool { return ev.server.Stats().Events == 1 },
		5*time.Second,
		20*time.Millisecond,
	)
	require.Len(t, ev.allowed, 1)
	require.Equal(t, egress.Allow{
		Target: egress.Target{Host: connectHost, Port: int(port)}, Rule: egress.RuleAt(0),
	}, <-ev.allowed)
	denyURL := fmt.Sprintf("https://%s:%d/proof", refusedHost, port)
	_, err := h.run(t, 20*time.Second, nounContainer, "exec", "--", workspace, "curl",
		"--silent", "--show-error", "--insecure", "--max-time", "15", denyURL)
	require.ErrorContains(t, err, "403")
	require.Eventually(
		t,
		func() bool { return ev.server.Stats().Events == 2 },
		5*time.Second,
		20*time.Millisecond,
	)
	require.Len(t, ev.denied, 1)
	require.Equal(t, egress.Denial{
		Target: egress.Target{Host: refusedHost, Port: int(port)}, Reason: egress.NotAllowed,
	}, <-ev.denied)
	require.Empty(t, ev.allowed)
	require.Equal(t, int32(1), origin.tcpConnections.Load(), "a denied host must never be dialed")
}

type connectOrigin struct {
	address        netip.AddrPort
	tcpConnections *atomic.Int32
}

func (o connectOrigin) allowRules() []poolconfig.AllowRule {
	port := []int{int(o.address.Port())}
	return []poolconfig.AllowRule{
		{Host: connectHost, Ports: port},
		{CIDR: netip.PrefixFrom(o.address.Addr(), 32).String(), Ports: port},
	}
}

func startConnectOrigin(t *testing.T) connectOrigin {
	t.Helper()
	ip := nativeOutboundIP(t)
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp4", net.JoinHostPort(ip, "0"))
	require.NoError(t, err)
	address := netip.MustParseAddrPort(ln.Addr().String())
	count := new(atomic.Int32)
	origin := httptest.NewUnstartedServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(io.LimitReader(r.Body, 100))
			if err != nil {
				http.Error(w, "read body", http.StatusBadRequest)
				return
			}
			_, _ = fmt.Fprintf(w, "reply:%s", body)
		}),
	)
	require.NoError(t, origin.Listener.Close())
	origin.Listener = ln
	origin.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			count.Add(1)
		}
	}
	origin.StartTLS()
	t.Cleanup(origin.Close)
	return connectOrigin{address, count}
}

func nativeOutboundIP(t *testing.T) string {
	t.Helper()
	var d net.Dialer
	conn, err := d.DialContext(t.Context(), "udp4", "192.0.2.1:9")
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	host, _, err := net.SplitHostPort(conn.LocalAddr().String())
	require.NoError(t, err)
	return host
}

type connectRunner struct {
	Runner
	origin netip.Addr
}

func (r connectRunner) RunProbe(
	ctx context.Context,
	id string,
	req StreamRequest,
) (provider.ExecResult, error) {
	return CLI{}.RunProbe(ctx, id, req)
}

func (r connectRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	if len(args) < 2 || args[0] != nounContainer || args[1] != verbCreate {
		return r.Runner.Run(ctx, args...)
	}
	end := slices.Index(args, "--")
	if end < 0 {
		return r.Runner.Run(ctx, args...)
	}
	if slices.Contains(args[:end], sidecarRoleLabel) {
		args = slices.Insert(
			args,
			end,
			"--add-host",
			connectHost+":"+r.origin.String(),
			"--add-host",
			refusedHost+":"+r.origin.String(),
		)
	}
	return r.Runner.Run(ctx, args...)
}
