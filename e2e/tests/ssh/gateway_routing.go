package ssh

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	cryptossh "golang.org/x/crypto/ssh"
)

const gwHostKeyFailure = "Host key verification failed"

func gwRoutingSpecs(h *gwHarness) {
	gwIt(
		"two grant usernames on one host port read different workspaces' marker files at the same time",
		h.routeTwoWorkspaces,
	)
	gwIt(
		"a key authorized for one route is refused on another route's username",
		h.routeKeyIsolation,
	)
	gwIt(
		"the client refuses a gateway whose host key is not in its known-hosts file",
		h.routeHostKeyCheck,
	)
}

func (h *gwHarness) routeTwoWorkspaces(ctx context.Context) {
	key := newGwKey()
	// One key with two grants: only the username picks the workspace.
	gA := h.grant(ctx, h.wsA, key, "route-a")
	gB := h.grant(ctx, h.wsB, key, "route-b")
	gomega.Expect(gA.ID).NotTo(gomega.Equal(gB.ID))
	client := h.client(key)

	shellA := client.openShell(ctx, gA.ID)
	shellB := client.openShell(ctx, gB.ID)

	gomega.Expect(shellA.shellRun("cat ~/marker")).To(gomega.Equal(h.wsA.marker))
	gomega.Expect(shellB.shellRun("cat ~/marker")).To(gomega.Equal(h.wsB.marker))
	// Both are connected now, through the one listener.
	connA, connB := h.sessionsOf(ctx, gA.ID), h.sessionsOf(ctx, gB.ID)
	gomega.Expect(connA).To(gomega.HaveLen(1))
	gomega.Expect(connB).To(gomega.HaveLen(1))
	gomega.Expect(connA[0].WorkspaceUID).To(gomega.Equal(h.wsA.uid))
	gomega.Expect(connB[0].WorkspaceUID).To(gomega.Equal(h.wsB.uid))
	gomega.Expect(h.status(ctx).Worker.ListenAddress).To(gomega.Equal(h.addr))
}

func (h *gwHarness) routeKeyIsolation(ctx context.Context) {
	keyA, keyB := newGwKey(), newGwKey()
	gA := h.grant(ctx, h.wsA, keyA, "only-a")
	gB := h.grant(ctx, h.wsB, keyB, "only-b")

	own := h.client(keyA).run(ctx, gA.ID, "cat ~/marker")
	crossed := h.client(keyA).run(ctx, gB.ID, "cat ~/marker")

	gomega.Expect(own.err).NotTo(gomega.HaveOccurred(), own.stderr)
	gomega.Expect(strings.TrimSpace(own.stdout)).To(gomega.Equal(h.wsA.marker))
	gomega.Expect(crossed.err).To(gomega.HaveOccurred())
	gomega.Expect(crossed.stdout).To(gomega.BeEmpty())
	gomega.Expect(crossed.stderr).To(gomega.ContainSubstring("Permission denied"))
	gomega.Expect(h.sessionsOf(ctx, gB.ID)).To(gomega.BeEmpty())
}

func (h *gwHarness) routeHostKeyCheck(ctx context.Context) {
	key := newGwKey()
	g := h.grant(ctx, h.wsA, key, "host-key")
	other := newGwKey().signer.PublicKey()
	wrong := filepath.Join(ginkgo.GinkgoT().TempDir(), "known_hosts")
	line := h.alias + " " + strings.TrimSpace(string(cryptossh.MarshalAuthorizedKey(other)))
	framework.ExpectNoError(os.WriteFile(wrong, []byte(line+"\n"), 0o600))

	bad := h.client(key).withKnownHosts(wrong).run(ctx, g.ID, "true")
	good := h.client(key).run(ctx, g.ID, "true")

	gomega.Expect(bad.err).To(gomega.HaveOccurred())
	gomega.Expect(bad.stderr).To(gomega.ContainSubstring(gwHostKeyFailure))
	gomega.Expect(good.err).NotTo(gomega.HaveOccurred(), good.stderr)
}
