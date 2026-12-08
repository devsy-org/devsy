package ssh

import (
	"context"
	"time"

	"github.com/onsi/gomega"
)

// The docker driver has no managed lifecycle owner: its per-user servers use
// the legacy activity file at /tmp/devsy.activity, which the server touches
// when it starts and every heartbeat interval until it exits. A managed lease
// (Kubernetes) is not observable on docker, so one final server process per
// connection stands for the one registration, and the file for the heartbeat.
const (
	gwHeartbeatWindow = 25 * time.Second
	gwIdleWindow      = 20 * time.Second
)

func gwActivitySpecs(h *gwHarness) {
	gwIt(
		"each connection holds one activity-tracked server that ends with it, and probes and an idle listener add none",
		h.activityLeases,
	)
	gwIt(
		"revoking a grant releases its activity-tracked server",
		h.activityReleasedOnRevoke,
	)
}

// drained waits until no gateway or owner session keeps a final server alive.
func (h *gwHarness) drained(ctx context.Context, ws *gwWorkspace) {
	gomega.Eventually(func() []string { return ws.finalServers(ctx) }).
		WithTimeout(gwLongWait).WithPolling(time.Second).Should(gomega.BeEmpty())
}

func (h *gwHarness) activityLeases(ctx context.Context) {
	ws := h.wsB
	key := newGwKey()
	g := h.grant(ctx, ws, key, "activity")
	client := h.client(key)
	h.drained(ctx, ws)
	base := ws.activityMTime(ctx)

	// Probes: bare TCP, a key query that never signs, a wrong key, and an idle
	// listener for longer than one heartbeat interval.
	for range 3 {
		h.probeTCP()
	}
	gomega.Expect(h.probeKeyQuery(g.ID, key)).To(gomega.HaveOccurred())
	gomega.Expect(h.client(newGwKey()).run(ctx, g.ID, "true").err).To(gomega.HaveOccurred())
	gomega.Consistently(func() []any {
		return []any{len(ws.finalServers(ctx)), ws.activityMTime(ctx)}
	}).WithTimeout(gwIdleWindow).WithPolling(time.Second).
		Should(gomega.Equal([]any{0, base}), "probes and an idle listener add no lease")

	// One connection with several sessions owns exactly one server.
	control, master := client.muxMaster(ctx, g.ID)
	mux := []string{"-o", control}
	first, second := client.spawn(ctx, g.ID, mux), client.spawn(ctx, g.ID, mux)
	gomega.Expect(first.shellRun("echo one")).To(gomega.Equal("one"))
	gomega.Expect(second.shellRun("echo two")).To(gomega.Equal("two"))
	gomega.Expect(ws.finalServers(ctx)).To(gomega.HaveLen(1),
		"several sessions on one connection share one server")
	h.requireHeartbeat(ctx, ws, base)

	// A second connection adds a second server, and only that one.
	other := client.openShell(ctx, g.ID)
	gomega.Expect(ws.finalServers(ctx)).To(gomega.HaveLen(2))
	other.kill()
	gomega.Eventually(func() int { return len(ws.finalServers(ctx)) }).
		WithTimeout(gwShortWait).WithPolling(gwPollEvery).Should(gomega.Equal(1))
	h.requireReleased(ctx, ws, master)
}

// requireHeartbeat checks that an open connection records activity, twice.
func (h *gwHarness) requireHeartbeat(ctx context.Context, ws *gwWorkspace, base int64) {
	mtime := func() int64 { return ws.activityMTime(ctx) }
	gomega.Eventually(mtime).WithTimeout(gwHeartbeatWindow).WithPolling(time.Second).
		Should(gomega.BeNumerically(">", base), "an open connection records activity")
	beat := mtime()
	gomega.Eventually(mtime).WithTimeout(gwHeartbeatWindow).WithPolling(time.Second).
		Should(gomega.BeNumerically(">", beat), "an open connection keeps recording activity")
}

// requireReleased closes the master connection and checks that its server
// ends and the heartbeat stops.
func (h *gwHarness) requireReleased(ctx context.Context, ws *gwWorkspace, master *gwProc) {
	master.kill()
	gomega.Eventually(func() []string { return ws.finalServers(ctx) }).
		WithTimeout(gwShortWait).WithPolling(gwPollEvery).Should(gomega.BeEmpty())
	last := ws.activityMTime(ctx)
	gomega.Consistently(func() int64 { return ws.activityMTime(ctx) }).
		WithTimeout(gwIdleWindow).WithPolling(time.Second).
		Should(gomega.Equal(last), "a closed connection no longer records activity")
}

func (h *gwHarness) activityReleasedOnRevoke(ctx context.Context) {
	ws := h.wsB
	key := newGwKey()
	g := h.grant(ctx, ws, key, "activity-revoked")
	h.drained(ctx, ws)
	shell := h.client(key).openShell(ctx, g.ID)
	gomega.Expect(ws.finalServers(ctx)).To(gomega.HaveLen(1))

	h.revoke(ctx, g.ID)

	gomega.Eventually(shell.exited).WithTimeout(gwShortWait).WithPolling(gwPollEvery).
		Should(gomega.BeTrue())
	gomega.Eventually(func() []string { return ws.finalServers(ctx) }).
		WithTimeout(gwShortWait).WithPolling(gwPollEvery).Should(gomega.BeEmpty(),
		"the server and its activity registration are released")
}
