//go:build !windows

package docker

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const dynamicHTTPAddress = "0.0.0.0:0"

type hostProbe struct {
	id   string
	port int
}

func (h *realDocker) startHostProbe(t *testing.T) hostProbe {
	t.Helper()
	id := h.startHTTPProbeAddress(t, "host", "", dynamicHTTPAddress)
	port, err := awaitProbePort(t.Context(), id)
	require.NoError(t, err)
	return hostProbe{id: id, port: port}
}

func awaitProbePort(ctx context.Context, id string) (int, error) {
	wait, cancel := context.WithTimeout(ctx, controlWait)
	defer cancel()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		port, err := pollProbePort(wait, id)
		if port != 0 || err != nil {
			return port, err
		}
		select {
		case <-wait.Done():
			return 0, probeStartupError(ctx, id, probeStatus(ctx, id))
		case <-ticker.C:
		}
	}
}

func pollProbePort(ctx context.Context, id string) (int, error) {
	cli := CLI{MaxOutput: 1 << 20}
	out, err := cli.Run(ctx, nounContainer, verbExec, "--", id, "netstat", "-lntp")
	if err == nil {
		return ownedProbePort(string(out)), nil
	}
	status := probeStatus(ctx, id)
	if strings.HasPrefix(status, "exited ") || strings.HasPrefix(status, "dead ") {
		return 0, probeStartupError(ctx, id, status)
	}
	return 0, nil
}

// The host namespace can contain other listeners, including other probe containers.
func ownedProbePort(listing string) int {
	port := 0
	for line := range strings.SplitSeq(listing, "\n") {
		fields := strings.Fields(line)
		if !isProbeSocket(fields) {
			continue
		}
		address, err := netip.ParseAddrPort(fields[3])
		if err != nil || address.Addr() != netip.IPv4Unspecified() || address.Port() == 0 ||
			port != 0 {
			return 0
		}
		port = int(address.Port())
	}
	return port
}

func isProbeSocket(fields []string) bool {
	return len(fields) == 7 && fields[0] == "tcp" && fields[5] == "LISTEN" && fields[6] == "1/httpd"
}

func probeStatus(ctx context.Context, id string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := (CLI{MaxOutput: 128}).Run(ctx, nounContainer, verbInspect, flagFormat,
		"{{.State.Status}} exit={{.State.ExitCode}}", "--", id)
	if err != nil {
		return "inspect unavailable"
	}
	return strings.TrimSpace(string(out))
}

func probeStartupError(ctx context.Context, id, status string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := (CLI{MaxOutput: 4096}).run(
		ctx, true, nounContainer, "logs", "--tail", "10", "--", id,
	)
	if err != nil {
		return fmt.Errorf("TCP control container %s state: %s; logs unavailable", id, status)
	}
	return fmt.Errorf("TCP control container %s state: %s; logs: %s",
		id, status, strings.TrimSpace(string(out)))
}

func TestOwnedProbePort(t *testing.T) {
	const owned = "tcp 0 0 0.0.0.0:52222 0.0.0.0:* LISTEN 1/httpd"
	for _, tc := range []struct {
		name string
		in   string
		want int
	}{
		{"only own port", "tcp 0 0 0.0.0.0:48421 0.0.0.0:* LISTEN -\n" + owned, 52222},
		{"other process", strings.Replace(owned, "1/httpd", "11/httpd", 1), 0},
		{"missing state", strings.Replace(owned, "LISTEN", "ESTABLISHED", 1), 0},
		{"invalid port", strings.Replace(owned, ":52222", ":65536", 1), 0},
		{"zero port", strings.Replace(owned, ":52222", ":0", 1), 0},
		{"wrong address", strings.Replace(owned, "0.0.0.0:52222", "127.0.0.1:52222", 1), 0},
		{"ambiguous", owned + "\n" + strings.Replace(owned, ":52222", ":52223", 1), 0},
	} {
		t.Run(tc.name, func(t *testing.T) { require.Equal(t, tc.want, ownedProbePort(tc.in)) })
	}
}

func TestRealInternalGatewayIsolationHostProbePorts(t *testing.T) {
	h := newRealDocker(t)
	first := h.startHTTPProbeAddress(t, "none", "", dynamicHTTPAddress)
	second := h.startHTTPProbeAddress(t, "container:"+first, "", dynamicHTTPAddress)
	p1, err := awaitProbePort(t.Context(), first)
	require.NoError(t, err)
	p2, err := awaitProbePort(t.Context(), second)
	require.NoError(t, err)
	require.NotEqual(t, p1, p2)
	h.expectHTTPProbe(t, first, "127.0.0.1", p1)
	h.expectHTTPProbe(t, second, "127.0.0.1", p2)
	t.Logf("live probe ports %d and %d both served the control body", p1, p2)
}

func TestRealInternalGatewayIsolationHostProbeStartupFailure(t *testing.T) {
	h := newRealDocker(t)
	const marker = "fixture-startup-canary"
	id := h.must(t, nounContainer, verbCreate, flagNetwork, "none", "--", testImage,
		"sh", "-ec", `echo "$1" >&2; exit 1`, "sh", marker)
	h.must(t, nounContainer, verbStart, "--", id)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	port, err := awaitProbePort(ctx, id)
	require.Zero(t, port)
	require.ErrorContains(t, err, "exited exit=1")
	require.ErrorContains(t, err, marker)
	require.NoError(t, ctx.Err())
	t.Log("startup error reported exit 1 and fixture stderr before the deadline")
}
