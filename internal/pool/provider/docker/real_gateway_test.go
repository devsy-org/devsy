//go:build !windows

package docker

import (
	"net/netip"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const controlWait = 30 * time.Second

const (
	leakProbeName    = "leak-probe.devsy-pool-dns.test"
	controlProbeName = "control-probe.devsy-pool-dns.test"
)

func TestRealInternalGatewayIsolation(t *testing.T) {
	h := newRealDocker(t)
	pool := realPool(t)
	control := provider.Spec{Pool: pool, Session: newRealSession(t, pool), Image: testImage}
	proof := control
	proof.Session = newRealSession(t, pool)
	proof.Egress = &provider.EgressSpec{}
	normal := realSessionNetwork(t, h, control)
	isolated := realSessionNetwork(t, h, proof)
	normalIP, err := normal.subnet()
	require.NoError(t, err)
	isolatedIP, err := isolated.ipv4Subnet(true)
	require.NoError(t, err)

	listener := h.startHostProbe(t)
	h.expectHTTPProbe(t, listener.id, "127.0.0.1", listener.port)
	normalWS := h.createGatewayWorkspace(t, control, normal.ID)
	h.expectHTTPProbe(t, normalWS, normalIP.gateway.String(), listener.port)
	t.Logf("default internal gateway %s reaches the host listener", normalIP.gateway)

	peer := h.startHTTPProbe(t, isolated.ID, proof.Session, 48375)
	isolatedWS := h.createGatewayWorkspace(t, proof, isolated.ID)
	peerAddr := h.must(t, nounContainer, verbInspect, flagFormat,
		"{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", "--", peer)
	h.expectHTTPProbe(t, isolatedWS, peerAddr, 48375)
	h.assertGatewayProbeTools(t, isolatedWS, peerAddr)
	h.assertGatewayUnreachable(t, listener, isolatedWS, isolatedIP)
	h.assertNoHostNeighbor(t, neighborProbe{
		workspace: isolatedWS, prefix: isolatedIP.prefix, peer: peerAddr, port: listener.port,
	})
	h.assertNoExternalDNS(t, isolatedWS)
}

func (h *realDocker) assertGatewayProbeTools(t *testing.T, workspace, peer string) {
	t.Helper()
	h.must(t, nounContainer, "exec", "--", workspace, "nc", "-z", "-w", "1", peer, "48375")
	addrs := h.must(
		t,
		nounContainer,
		"exec",
		"--",
		workspace,
		"ip",
		"-4",
		"addr",
		"show",
		"dev",
		"lo",
	)
	require.Contains(t, addrs, "inet 127.0.0.1/8", "workspace loopback address")
}

func (h *realDocker) assertNoExternalDNS(t *testing.T, workspace string) {
	t.Helper()
	if os.Getenv(requireNative) == "1" {
		require.True(t, h.nativeLinux(t), "native Linux Docker daemon required")
	}
	// The trailing dot stops the host's search domain from being appended.
	out, err := h.run(t, time.Minute, nounContainer, "exec", "--", workspace, "sh", "-c",
		`nslookup -type=A -timeout=2 -retry=1 pool-peer. 2>&1; echo "rc=$?"`)
	require.NoError(t, err, out)
	require.Contains(t, out, "rc=0", out)
	h.assertExternalLookupFails(t, workspace)
	h.assertDNSLeakProbeFails(t, workspace)
	control := h.startHTTPProbe(t, "bridge", "", 48376)
	out, err = h.run(t, time.Minute, nounContainer, "exec", "--", control,
		"nslookup", "-type=A", "-timeout=2", "-retry=1", "example.com")
	if os.Getenv(requireNative) == "1" {
		require.NoError(t, err, "a default bridge workspace must resolve external names: %s", out)
	}
	t.Logf("external lookup control (default bridge): err=%v", err)
	out, err = h.run(t, 5*time.Second, nounContainer, "exec", "--", control,
		"nslookup", "-type=A", "-timeout=1", "-retry=1", controlProbeName+".", "192.0.2.53")
	t.Logf("default bridge DNS capture probe: err=%v output=%s", err, out)
}

func (h *realDocker) assertExternalLookupFails(t *testing.T, workspace string) {
	t.Helper()
	out, err := h.run(t, time.Minute, nounContainer, "exec", "--", workspace, "sh", "-c",
		`nslookup -type=A -timeout=2 -retry=1 example.com 2>&1; echo "rc=$?"`)
	require.NoError(t, err, out)
	require.Regexp(t, `SERVFAIL|REFUSED`, out, "the resolver must answer with a failure")
	require.NotContains(t, out, "rc=0", out)
	t.Logf("isolated workspace cannot resolve example.com: %s", out)
}

func (h *realDocker) assertDNSLeakProbeFails(t *testing.T, workspace string) {
	t.Helper()
	probe := h.lookupDNSProbe(t, workspace, leakProbeName)
	require.Regexp(t, `(?m)^rc=[1-9][0-9]*$`, probe, "isolated DNS capture probe must fail")
	require.Regexp(t, `SERVFAIL|REFUSED|NXDOMAIN`, probe, "the resolver must answer with a failure")
	t.Logf("isolated workspace DNS capture probe: %s", probe)
}

func (h *realDocker) lookupDNSProbe(t *testing.T, workspace, name string) string {
	t.Helper()
	out, err := h.run(t, time.Minute, nounContainer, "exec", "--", workspace, "sh", "-c",
		`command -v nslookup >/dev/null || exit 127
		nslookup -type=A -timeout=2 -retry=1 "$1" 2>&1
		printf '\nrc=%s\n' "$?"`, "sh", name+".")
	require.NoError(t, err, out)
	return out
}

type neighborProbe struct {
	workspace, peer string
	prefix          netip.Prefix
	port            int
}

func (h *realDocker) assertNoHostNeighbor(t *testing.T, probe neighborProbe) {
	t.Helper()
	workspace, prefix, peer := probe.workspace, probe.prefix, probe.peer
	wsIP := h.must(t, nounContainer, verbInspect, flagFormat,
		"{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", "--", workspace)
	for addr := prefix.Addr().Next(); prefix.Contains(addr); addr = addr.Next() {
		if addr.String() == wsIP || addr.String() == peer {
			continue
		}
		h.assertTCPBlocked(t, workspace, addr.String(), probe.port)
		entry := h.must(
			t,
			nounContainer,
			"exec",
			"--",
			workspace,
			"ip",
			"neigh",
			"show",
			"to",
			addr.String(),
		)
		require.NotContains(t, entry, "lladdr")
		t.Logf("unused on-link address %s did not resolve a neighbor", addr)
		return
	}
	t.Fatal("no unused address in the session subnet")
}

func realSessionNetwork(t *testing.T, h *realDocker, spec provider.Spec) netInfo {
	t.Helper()
	uid := h.must(t, networkCreateArgs(spec, testRootFor(spec.Pool))...)
	raw := h.must(t, kindNetwork, verbInspect, flagFormat, "{{json .}}", "--", uid)
	n, err := parseNetwork([]byte(raw))
	require.NoError(t, err)
	require.NoError(t, n.checkInternal(spec.Pool, spec.Session, spec.Egress != nil))
	return n
}

func (h *realDocker) startHTTPProbe(t *testing.T, network, id string, port int) string {
	t.Helper()
	return h.startHTTPProbeAddress(t, network, id, strconv.Itoa(port))
}

func (h *realDocker) startHTTPProbeAddress(t *testing.T, network, id, address string) string {
	t.Helper()
	name := "devsy-pool-gateway-listener-" + newRealSession(t, "probe")
	args := []string{nounContainer, verbCreate, "--name", name, flagNetwork, network}
	if id != "" {
		args = append(args, flagLabel, provider.LabelSession+"="+id, "--network-alias", "pool-peer")
	}
	args = append(args, "--init=false", "--", testImage, "sh", "-ec",
		`mkdir /www; echo pool-proof >/www/index.html; exec httpd -f -p "$1" -h /www`,
		"sh", address)
	uid := h.must(t, args...)
	h.must(t, nounContainer, verbStart, "--", uid)
	return uid
}

func (h *realDocker) createGatewayWorkspace(
	t *testing.T,
	spec provider.Spec,
	network string,
) string {
	t.Helper()
	args := workspaceCreateFlags(spec, network, testRootFor(spec.Pool))
	args = append(args, "--cap-drop", "NET_RAW", flagSecurityOpt, noPrivileges,
		"--", spec.Image, "sleep", "90")
	id := h.must(t, args...)
	h.must(t, nounContainer, verbStart, "--", id)
	return id
}

func (h *realDocker) expectHTTPProbe(t *testing.T, id, address string, port int) {
	t.Helper()
	url := "http://" + address + ":" + strconv.Itoa(port) + "/"
	// A started container can take a while to bind on a busy runner, so a
	// control gets a long budget. The blocked checks below do not.
	reached := assert.Eventually(t, func() bool {
		out, err := h.run(
			t,
			5*time.Second,
			nounContainer,
			"exec",
			"--",
			id,
			"wget",
			"-T",
			"2",
			"-qO-",
			url,
		)
		return err == nil && out == "pool-proof"
	}, controlWait, 200*time.Millisecond, "TCP control could not reach %s", url)
	if !reached {
		t.Fatal(probeStartupError(t.Context(), id, probeStatus(t.Context(), id)))
	}
}

func (h *realDocker) assertGatewayUnreachable(
	t *testing.T,
	listener hostProbe,
	workspace string,
	sub subnet,
) {
	t.Helper()
	hostIPs := h.must(t, nounContainer, "exec", "--", listener.id, "ip", "-4", "addr")
	for line := range strings.SplitSeq(hostIPs, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && fields[0] == "inet" {
			prefix, err := netip.ParsePrefix(fields[1])
			require.NoError(t, err)
			require.False(
				t,
				sub.prefix.Contains(prefix.Addr()),
				"host owns address on isolated network",
			)
		}
	}
	target := sub.prefix.Addr().Next().String()
	routes := h.must(t, nounContainer, "exec", "--", workspace, "ip", "route")
	require.NotRegexp(t, `(?m)^default\b`, routes)
	for _, port := range []int{listener.port, 22, 80, 443, 2375, 2376} {
		h.assertTCPBlocked(t, workspace, target, port)
	}
	t.Logf(
		"isolated subnet %s: host has no address; TCP from workspace to %s blocked",
		sub.prefix,
		target,
	)
}

func (h *realDocker) assertTCPBlocked(t *testing.T, workspace, address string, port int) {
	t.Helper()
	_, err := h.run(t, 3*time.Second, nounContainer, "exec", "--", workspace, "sh", "-c",
		`nc -z -w 1 "$1" "$2"; test "$?" -eq 1`, "sh", address, strconv.Itoa(port))
	require.NoError(t, err, "TCP probe to %s:%d must return a connection failure", address, port)
}
