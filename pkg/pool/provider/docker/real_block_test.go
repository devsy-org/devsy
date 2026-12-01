//go:build !windows

package docker

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy-signals/attrkey"
	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/pkg/pool/audit"
	"github.com/devsy-org/devsy/pkg/pool/egress"
	"github.com/devsy-org/devsy/pkg/pool/egress/events"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/stretchr/testify/require"
)

const (
	blockHost     = "host.docker.internal"
	blockHostPort = 48374
	metadataHost  = "169.254.169.254"
	verbExec      = "exec"
)

var ipv6MetadataHosts = []string{"fd00:ec2::254", "::ffff:" + metadataHost}

type realBlockWorkspace struct {
	h    *realDocker
	name string
}

func (w realBlockWorkspace) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return w.h.run(t, 10*time.Second,
		append([]string{nounContainer, verbExec, "--user", "0", "--", w.name}, args...)...)
}

func (w realBlockWorkspace) directHTTP(t *testing.T, host string, port int) (string, error) {
	t.Helper()
	return w.run(t, "sh", "-ec", `
		unset HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY FTP_PROXY
		unset http_proxy https_proxy all_proxy no_proxy ftp_proxy
		exec curl -q --silent --show-error --verbose --fail --connect-timeout 2 --max-time 4 \
			--write-out 'connected=%{num_connects}%{stderr}connected=%{num_connects}' "$1"
	`, "sh", "http://"+host+":"+strconv.Itoa(port)+"/")
}

func (h *realDocker) buildBlockWorkspace(t *testing.T, session string) string {
	t.Helper()
	return h.buildWorkspaceImage(t, "devsy-pool-connect-test:"+session,
		"FROM "+curlImage+"\nUSER 0\nRUN apk add --no-cache bind-tools iproute2 iputils-ping\n"+
			"ENTRYPOINT [\"/bin/sleep\"]\nCMD [\"300\"]\n")
}

func (h *realDocker) blockControl(
	t *testing.T, image string, host netip.Addr,
) realBlockWorkspace {
	t.Helper()
	id := h.must(t, nounContainer, verbCreate, "--network", "bridge",
		"--add-host", blockHost+":"+host.String(), "--", image)
	t.Cleanup(func() { h.must(t, removeRealArgs(nounContainer, []string{id})...) })
	h.must(t, nounContainer, verbStart, "--", id)
	return realBlockWorkspace{h: h, name: id}
}

func (w realBlockWorkspace) sessionGateway(t *testing.T, id string) string {
	t.Helper()
	raw := w.h.must(t, kindNetwork, verbInspect, flagFormat, "{{json .}}", "--", resourcePrefix+id)
	network, err := parseNetwork([]byte(raw))
	require.NoError(t, err)
	sub, err := network.ipv4Subnet(true)
	require.NoError(t, err)
	if sub.gateway.IsValid() {
		return sub.gateway.String()
	}
	// In isolated mode Docker may omit the gateway. Probe the address a
	// regular bridge would assign to the host, as in the gateway test.
	return sub.prefix.Addr().Next().String()
}

type blockTarget struct {
	host   string
	port   int
	reason egress.Reason
}

// urlHost brackets an IPv6 literal for use in a URL. The proxy records the
// literal without brackets.
func (t blockTarget) urlHost() string {
	if strings.Contains(t.host, ":") {
		return "[" + t.host + "]"
	}
	return t.host
}

// The proxy never records an internal name. It refuses the request as bad and
// redacts the address, so the name is absent from the event and the audit.
func (t blockTarget) redacted() bool { return t.reason == egress.BadRequest }

func (t blockTarget) recorded() egress.Target {
	if t.redacted() {
		return egress.Target{Port: t.port, AddressRedacted: true}
	}
	return egress.Target{Host: t.host, Port: t.port}
}

func (w realBlockWorkspace) assertHostBoundary(t *testing.T, control realBlockWorkspace) {
	t.Helper()
	listener := w.h.startHTTPProbe(t, "host", "", blockHostPort)
	w.h.expectHTTPProbe(t, listener, "127.0.0.1", blockHostPort)
	gateway := w.h.must(t, nounContainer, verbInspect, flagFormat,
		"{{.NetworkSettings.Networks.bridge.Gateway}}", "--", control.name)
	for _, host := range []string{gateway, blockHost} {
		out, err := control.directHTTP(t, host, blockHostPort)
		require.NoError(t, err, host)
		require.Equal(t, "pool-proof\nconnected=1", out, host)
	}
	_, err := w.run(t, "ip", "-4", "route", "get", metadataHost)
	require.Error(t, err)
	require.Regexp(t, `Network (is )?unreachable`, err.Error())
}

func (w realBlockWorkspace) assertNoDirectConnection(
	t *testing.T, target blockTarget, hostIP netip.Addr,
) {
	t.Helper()
	_, err := w.directHTTP(t, target.urlHost(), target.port)
	require.Error(t, err)
	require.Regexp(t, `curl: \((7|28)\)`, err.Error(), target.host)
	require.ErrorContains(t, err, "connected=0", target.host)
	if target.host == blockHost {
		require.ErrorContains(t, err, "Trying "+hostIP.String()+":"+strconv.Itoa(target.port))
	}
}

func (w realBlockWorkspace) assertProxyBlock(t *testing.T, ev *realEvents, target blockTarget) {
	t.Helper()
	_, err := w.run(t, "curl", "-q", "--silent", "--show-error", "--insecure", "--max-time", "5",
		"https://"+target.urlHost()+":"+strconv.Itoa(target.port)+"/")
	require.ErrorContains(t, err, "CONNECT tunnel failed, response 403", target.host)
	select {
	case d := <-ev.denied:
		require.Equal(t, target.recorded(), d.Target)
		require.Equal(t, target.reason, d.Reason)
	case <-time.After(5 * time.Second):
		t.Fatalf("no proxy denial for %s:%d", target.host, target.port)
	}
}

func (w realBlockWorkspace) assertAddresses(t *testing.T, opts realBlockChecks) {
	t.Helper()
	// Start rejects ExtraHosts. Map the name inside the running workspace instead.
	out, err := w.run(t, "sh", "-ec", `printf '\n%s\t%s\n' "$1" "$2" >> /etc/hosts`,
		"sh", opts.hostIP.String(), blockHost)
	require.NoError(t, err, out)
	w.assertHostBoundary(t, opts.control)
	baseline := opts.events.server.Stats().Events
	targets := []blockTarget{
		{metadataHost, 80, egress.IPLiteral},
		{w.sessionGateway(t, opts.session), blockHostPort, egress.IPLiteral},
		{blockHost, blockHostPort, egress.BadRequest},
	}
	for _, host := range ipv6MetadataHosts {
		targets = append(targets, blockTarget{host, 80, egress.IPLiteral})
	}
	// On this IPv4-only network, a failed direct IPv6 attempt cannot show
	// whether policy refused it. The CONNECT response and audit can.
	for _, target := range targets {
		w.assertNoDirectConnection(t, target, opts.hostIP)
		w.assertProxyBlock(t, opts.events, target)
	}
	require.Eventually(
		t,
		func() bool { return opts.events.server.Stats().Events == baseline+len(targets) },
		5*time.Second,
		20*time.Millisecond,
	)
	records := opts.audit.records(t)
	require.Len(t, records, 2+len(targets))
	for i, target := range targets {
		assertBlockDenial(t, records[i+2], opts.session, target)
		t.Logf(
			"%s: no direct connection; CONNECT denied and audited",
			target.urlHost(),
		)
	}
}

type realBlockChecks struct {
	control realBlockWorkspace
	hostIP  netip.Addr
	events  *realEvents
	audit   realBlockAudit
	session string
}

func (w realBlockWorkspace) assertBlocks(t *testing.T, opts realBlockChecks) {
	t.Helper()
	t.Run("host_addresses", func(t *testing.T) { w.assertAddresses(t, opts) })
	t.Run("ipv6_loopback_reachability", w.assertIPv6LoopbackReachability)
	t.Run("direct_dns", w.assertDirectDNS)
	t.Run(
		"network_capabilities",
		func(t *testing.T) { w.assertNetworkCapabilities(t, opts.control) },
	)
}

// The host control proves the listener is up. The workspace's ::1 is its own
// loopback and bypasses the proxy, so this is not a policy check.
func (w realBlockWorkspace) assertIPv6LoopbackReachability(t *testing.T) {
	t.Helper()
	const host = "::1"
	probe := httptest.NewUnstartedServer(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
	)
	require.NoError(t, probe.Listener.Close())
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp6", net.JoinHostPort(host, "0"))
	require.NoError(t, err)
	probe.Listener = ln
	probe.Start()
	t.Cleanup(probe.Close)

	client := probe.Client()
	client.Timeout = 4 * time.Second
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, probe.URL, nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err, "host IPv6 loopback control")
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusNoContent, resp.StatusCode)

	port := int(netip.MustParseAddrPort(ln.Addr().String()).Port())
	w.assertNoDirectConnection(t, blockTarget{host: host, port: port}, netip.Addr{})
}

func (w realBlockWorkspace) assertDirectDNS(t *testing.T) {
	t.Helper()
	for _, transport := range []string{"+notcp", "+tcp"} {
		out, err := w.run(t, "dig", "-r", "-4", transport, "+ignore", "+tries=1", "+timeout=2",
			"@127.0.0.11", "egress.", "A", "+short")
		require.NoError(t, err, "embedded DNS control %s: %s", transport, out)
		addr, err := netip.ParseAddr(out)
		require.NoError(t, err, "embedded DNS control %s", transport)
		require.True(t, addr.Is4(), "embedded DNS control %s", transport)

		out, err = w.run(t, "dig", "-r", "-4", transport, "+ignore", "+tries=1", "+timeout=2",
			"@1.1.1.1", leakProbeName+".", "A")
		var exit *exec.ExitError
		require.ErrorAs(
			t,
			err,
			&exit,
			"public DNS unexpectedly reachable over %s: %s",
			transport,
			out,
		)
		require.Equal(t, 9, exit.ExitCode(), "expected no DNS reply over %s: %s", transport, out)
	}
}

func (w realBlockWorkspace) assertNetworkCapabilities(t *testing.T, control realBlockWorkspace) {
	t.Helper()
	// Identifier zero forces iputils ping to open a raw socket before sending.
	ping := []string{"ping", "-e", "0", "-c", "1", "-W", "1", "127.0.0.1"}
	out, err := control.run(t, ping...)
	require.NoError(t, err, out)
	_, err = w.run(t, ping...)
	require.ErrorContains(t, err, "Operation not permitted")

	out, err = w.run(t, "ip", "-4", "route")
	require.NoError(t, err, out)
	for _, verb := range []string{"add", "replace"} {
		_, err := w.run(t, "ip", "-4", "route", verb, "192.0.2.0/24", "dev", "lo")
		require.ErrorContains(t, err, "RTNETLINK answers: Operation not permitted")
	}
}

type realBlockAudit struct {
	store *audit.Store
	rec   *events.Recorder
}

func newRealBlockAudit(t *testing.T, spec provider.Spec) realBlockAudit {
	t.Helper()
	const version = "sha256:0000000000000000000000000000000000000000000000000000000000000001"
	store, err := audit.Open(filepath.Join(t.TempDir(), "audit"))
	require.NoError(t, err)
	writer, err := audit.NewWriter(store, audit.WriterConfig{
		Pool: spec.Pool, Host: "h_test", PolicyVersion: version, ConfigVersion: version,
	})
	require.NoError(t, err)
	rec, err := events.New(events.Config{
		Sink:        writer,
		Session:     spec.Session,
		Actor:       envelope.Actor{Kind: envelope.ActorAgent, ID: "test-agent"},
		ShowAddress: func(string) bool { return true },
	})
	require.NoError(t, err)
	return realBlockAudit{store: store, rec: rec}
}

func (a realBlockAudit) records(t *testing.T) []envelope.Envelope {
	t.Helper()
	require.NoError(t, a.rec.Flush())
	require.Equal(t, events.Stats{}, a.rec.Stats())
	var records []envelope.Envelope
	require.NoError(t, a.store.Scan("", "", func(_ string, raw []byte) error {
		record, err := envelope.DecodeStrict(raw)
		if err != nil {
			return err
		}
		records = append(records, record)
		return nil
	}))
	return records
}

func (a realBlockAudit) assertConnect(t *testing.T, session string, port int) {
	t.Helper()
	records := a.records(t)
	require.Len(t, records, 2)
	deny, allow := records[0], records[1]
	assertBlockDenial(t, deny, session, blockTarget{refusedHost, port, egress.NotAllowed})
	require.Equal(t, session, allow.Session)
	require.Equal(t, envelope.AuditEgressAllowSummary, allow.Type)
	require.Equal(t, connectHost, allow.Data[attrkey.ServerAddress])
	require.Equal(t, json.Number(strconv.Itoa(port)), allow.Data[attrkey.ServerPort])
	require.Equal(t, json.Number("1"), allow.Data[attrkey.EgressCount])
	require.Equal(t, json.Number("0"), allow.Data[attrkey.EgressRuleIndex])
}

func assertBlockDenial(t *testing.T, record envelope.Envelope, session string, target blockTarget) {
	t.Helper()
	require.Equal(t, session, record.Session)
	require.Equal(t, envelope.AuditEgressDeny, record.Type)
	if target.redacted() {
		require.Equal(t, true, record.Data[attrkey.EgressAddressRedacted])
		require.NotContains(t, record.Data, attrkey.ServerAddress)
	} else {
		require.Equal(t, target.host, record.Data[attrkey.ServerAddress])
	}
	require.Equal(t, string(target.reason), record.Data[attrkey.EgressReason])
	require.Equal(t, json.Number(strconv.Itoa(target.port)), record.Data[attrkey.ServerPort])
}
