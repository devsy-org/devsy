package ssh

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/gofrs/flock"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// gwConnectingSettle is how long a revoked pending connection is watched after
// the workspace lock is released.
const gwConnectingSettle = 5 * time.Second

// startOwnerSession runs the owner's ordinary `devsy workspace ssh` and keeps
// it open. It is the local connection that revocation must not disturb.
func (h *gwHarness) startOwnerSession(ctx context.Context, ws *gwWorkspace) *gwProc {
	bin := filepath.Join(h.f.DevsyBinDir, h.f.DevsyBinName)
	//nolint:gosec // the suite runs its own devsy binary
	cmd := exec.CommandContext(ctx, bin, "workspace", "ssh", ws.id,
		"--command", "echo owner-ready; sleep 900")
	cmd.Env = os.Environ()
	p := startProc(cmd)
	p.expect("owner-ready", gwLongWait)

	return p
}

func gwRevocationSpecs(h *gwHarness) {
	gwIt(
		"revoking one grant ends its shell and forwarded transport while another grant and the owner's session continue",
		h.revokeOneGrant,
	)
	gwIt(
		"revoking a grant while its workspace is still starting ends the pending connection",
		h.revokeWhileStarting,
	)
	gwIt(
		"disconnect closes one connection and leaves the grant usable",
		h.revokeDisconnectKeepsGrant,
	)
}

func (h *gwHarness) revokeOneGrant(ctx context.Context) {
	keyA, keyB := newGwKey(), newGwKey()
	gA := h.grant(ctx, h.wsA, keyA, "revoke-me")
	gB := h.grant(ctx, h.wsB, keyB, "keep-me")
	h.wsA.serveForward(ctx)
	clientA, clientB := h.client(keyA), h.client(keyB)
	shellA := clientA.openShell(ctx, gA.ID)
	forwardA, local := clientA.forward(ctx, gA.ID, gwForwardPort)
	shellB := clientB.openShell(ctx, gB.ID)
	owner := h.startOwnerSession(ctx, h.wsA)
	reply, err := readForward(local)
	framework.ExpectNoError(err)
	gomega.Expect(reply).To(gomega.Equal(gwForwardReply))
	gomega.Expect(h.sessionsOf(ctx, gA.ID)).To(gomega.HaveLen(2))

	res := h.revoke(ctx, gA.ID)

	gomega.Expect(res.AppliedBy).To(gomega.Equal("worker"),
		"a running worker acknowledges the generation itself")
	gomega.Eventually(shellA.exited).WithTimeout(gwShortWait).WithPolling(gwPollEvery).
		Should(gomega.BeTrue(), "the revoked terminal must close")
	gomega.Eventually(forwardA.exited).WithTimeout(gwShortWait).WithPolling(gwPollEvery).
		Should(gomega.BeTrue(), "the revoked forward must close")
	h.expectSessions(ctx, gA.ID, 0)
	_, err = readForward(local)
	gomega.Expect(err).To(gomega.HaveOccurred(), "the forwarded port is gone")

	gomega.Expect(shellB.shellRun("cat ~/marker")).To(gomega.Equal(h.wsB.marker))
	gomega.Expect(h.sessionsOf(ctx, gB.ID)).To(gomega.HaveLen(1))
	gomega.Expect(owner.exited()).To(gomega.BeFalse(), "the owner's local session continues")
	gomega.Expect(h.ownerSh(ctx, h.wsA, "echo owner-again")).
		To(gomega.ContainSubstring("owner-again"))
	denied := clientA.run(ctx, gA.ID, "echo should-not-run")
	gomega.Expect(denied.err).To(gomega.HaveOccurred())
	gomega.Expect(denied.stdout).To(gomega.BeEmpty())
	gomega.Expect(h.grantState(ctx, gA.ID)).To(gomega.Equal("revoked"))
}

// holdWorkspaceLock takes the workspace operation lock that the gateway
// backend needs before it starts a workspace. It returns the release, which
// also runs at the end of the spec. The harness shares this process's Devsy
// home, so the lock path resolves to the one the worker waits on.
func holdWorkspaceLock(contextName string, ws *gwWorkspace) func() {
	ginkgo.GinkgoHelper()
	path, err := clientimplementation.WorkspaceLockPath(contextName, ws.id)
	framework.ExpectNoError(err)
	fl := flock.New(path)
	locked, err := fl.TryLock()
	framework.ExpectNoError(err)
	gomega.Expect(locked).To(gomega.BeTrue(), "the workspace lock must be free to take")
	release := sync.OnceFunc(func() { _ = fl.Unlock() })
	ginkgo.DeferCleanup(release)

	return release
}

// revokeWhileStarting holds the workspace lock, so the backend cannot become
// ready: the connection stays in the connecting phase until the revoke lands.
// After the lock is released, a revoked connection must not start the
// workspace or open any channel.
func (h *gwHarness) revokeWhileStarting(ctx context.Context) {
	key := newGwKey()
	g := h.grant(ctx, h.wsL, key, "pending")
	framework.ExpectNoError(h.f.DevsyStop(ctx, h.wsL.id))
	gomega.Expect(h.wsL.state(ctx)).To(gomega.Equal("exited"))
	release := holdWorkspaceLock(g.Context, h.wsL)

	client := h.client(key).spawn(ctx, g.ID, nil)
	gomega.Eventually(func() ([]string, error) {
		conns, err := h.sessions(ctx, g.ID)
		var phases []string
		for _, c := range conns {
			phases = append(phases, c.Phase)
		}

		return phases, err
	}).WithTimeout(gwShortWait).WithPolling(100*time.Millisecond).
		Should(gomega.ContainElement("connecting"),
			"the connection is registered while the workspace lock is held")
	h.revoke(ctx, g.ID)

	gomega.Eventually(client.exited).WithTimeout(gwShortWait).WithPolling(gwPollEvery).
		Should(gomega.BeTrue())
	gomega.Expect(client.exitCode()).NotTo(gomega.BeZero())
	h.expectSessions(ctx, g.ID, 0)
	release()
	gomega.Consistently(func() string { return h.wsL.state(ctx) }).
		WithTimeout(gwConnectingSettle).WithPolling(gwPollEvery).
		Should(gomega.Equal("exited"), "the revoked connection never started the workspace")
	gomega.Expect(client.out.String()).To(gomega.BeEmpty(), "no channel ever opened")
	again := h.client(key).run(ctx, g.ID, "true")
	gomega.Expect(again.err).To(gomega.HaveOccurred())
}

func (h *gwHarness) revokeDisconnectKeepsGrant(ctx context.Context) {
	key := newGwKey()
	g := h.grant(ctx, h.wsB, key, "disconnect")
	client := h.client(key)
	shell := client.openShell(ctx, g.ID)
	conns := h.sessionsOf(ctx, g.ID)
	gomega.Expect(conns).To(gomega.HaveLen(1))

	_, err := h.gw(ctx, "disconnect", conns[0].ID)

	framework.ExpectNoError(err)
	gomega.Eventually(shell.exited).WithTimeout(gwShortWait).WithPolling(gwPollEvery).
		Should(gomega.BeTrue())
	again := client.run(ctx, g.ID, "id -u")
	gomega.Expect(again.err).NotTo(gomega.HaveOccurred(), again.stderr)
}
