package ssh

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// gwWorkerState is the part of the worker state file the suite reads.
type gwWorkerState struct {
	Process gwProcessRef `json:"process"`
}

type gwProcessRef struct {
	PID int `json:"pid"`
}

// workerPID reads the supervised worker's process ID from its state file.
func (h *gwHarness) workerPID() int {
	ginkgo.GinkgoHelper()
	data, err := os.ReadFile(filepath.Join(h.home, "gateway", "worker.json"))
	framework.ExpectNoError(err)
	var st gwWorkerState
	framework.ExpectNoError(json.Unmarshal(data, &st))

	return st.Process.PID
}

// listening reports whether anything accepts TCP connections on addr.
func listening(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()

	return true
}

func gwListenerSpecs(h *gwHarness) {
	gwIt(
		"start twice keeps one worker, restart keeps the host key fingerprint, "+
			"and a port conflict is reported without scanning",
		h.listenerLifecycle,
	)
}

func (h *gwHarness) listenerLifecycle(ctx context.Context) {
	key := newGwKey()
	g := h.grant(ctx, h.wsA, key, "listener")
	pid := h.requireStartTwiceKeepsOneWorker(ctx)
	h.requireRestartKeepsFingerprint(ctx)
	conflict := h.requireConflictReported(ctx)

	// Once the port is free the same setup comes up on exactly that port.
	_, err := h.gw(ctx, "start")
	framework.ExpectNoError(err)
	up := h.status(ctx)
	gomega.Expect(up.Worker.State).To(gomega.Equal("listening"))
	gomega.Expect(up.Worker.ListenAddress).To(gomega.Equal(conflict))
	gomega.Expect(up.HostKeyFingerprint).To(gomega.Equal(h.fingerprint))
	gomega.Expect(h.workerPID()).NotTo(gomega.Equal(pid), "the restart is a new process")

	// Move it back to the address the other specs use, with the worker running.
	_, err = h.gw(ctx, "configure", "--listen", h.addr)
	framework.ExpectNoError(err)
	gomega.Eventually(func() string { return h.status(ctx).Worker.ListenAddress }).
		WithTimeout(gwShortWait).WithPolling(gwPollEvery).Should(gomega.Equal(h.addr))
	gomega.Expect(listening(conflict)).To(gomega.BeFalse())
	res := h.client(key).run(ctx, g.ID, "id -u")
	gomega.Expect(res.err).NotTo(gomega.HaveOccurred(), res.stderr)
	gomega.Expect(strings.TrimSpace(res.stdout)).To(gomega.Equal("1234"))
}

// requireStartTwiceKeepsOneWorker starts the running gateway again and
// returns the one worker's process ID.
func (h *gwHarness) requireStartTwiceKeepsOneWorker(ctx context.Context) int {
	ginkgo.GinkgoHelper()
	before := h.status(ctx)
	pid := h.workerPID()
	gomega.Expect(before.HostKeyFingerprint).To(gomega.Equal(h.fingerprint))
	for range 2 {
		_, err := h.gw(ctx, "start")
		framework.ExpectNoError(err)
	}
	again := h.status(ctx)
	gomega.Expect(h.workerPID()).To(gomega.Equal(pid), "start twice must not add a worker")
	gomega.Expect(again.Worker.StartedAt).To(gomega.Equal(before.Worker.StartedAt))
	gomega.Expect(again.Worker.ListenAddress).To(gomega.Equal(h.addr))

	return pid
}

// requireRestartKeepsFingerprint stops the worker and checks that the listener
// is closed and the host key the clients already trust is unchanged.
func (h *gwHarness) requireRestartKeepsFingerprint(ctx context.Context) {
	ginkgo.GinkgoHelper()
	_, err := h.gw(ctx, "stop")
	framework.ExpectNoError(err)
	gomega.Eventually(func() string { return h.status(ctx).Worker.State }).
		WithTimeout(gwShortWait).WithPolling(gwPollEvery).Should(gomega.Equal("stopped"))
	gomega.Expect(listening(h.addr)).To(gomega.BeFalse(), "stop closes the listener")
	gomega.Expect(h.status(ctx).HostKeyFingerprint).To(gomega.Equal(h.fingerprint))
}

// requireConflictReported has another process hold the configured port and
// checks that start reports it and does not move to another port. It returns
// the contested address with the port released again.
func (h *gwHarness) requireConflictReported(ctx context.Context) string {
	ginkgo.GinkgoHelper()
	held, err := net.Listen("tcp", gwFreePort())
	framework.ExpectNoError(err)
	ginkgo.DeferCleanup(func() { _ = held.Close() })
	conflict := held.Addr().String()
	_, err = h.gw(ctx, "configure", "--listen", conflict)
	framework.ExpectNoError(err)

	_, err = h.gw(ctx, "start")

	gomega.Expect(err).To(gomega.HaveOccurred())
	gomega.Expect(err.Error()).To(gomega.ContainSubstring("could not bind"))
	failed := h.status(ctx)
	gomega.Expect(failed.Worker.State).To(gomega.Equal("bind-failed"))
	gomega.Expect(failed.Worker.Error).NotTo(gomega.BeEmpty())
	gomega.Expect(failed.Worker.ListenAddress).To(gomega.BeEmpty(), "no fallback port is opened")
	gomega.Expect(failed.Gateway.ListenAddress).To(gomega.Equal(conflict))
	gomega.Expect(listening(h.addr)).To(gomega.BeFalse())
	framework.ExpectNoError(held.Close())

	return conflict
}
