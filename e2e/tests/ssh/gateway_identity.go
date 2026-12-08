package ssh

import (
	"context"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func gwIdentitySpecs(h *gwHarness) {
	gwIt("renaming a workspace keeps the same grant working", h.identityRename)
	gwIt(
		"deleting a workspace and creating one with the same ID denies the old grant",
		h.identityDeleteRecreate,
	)
	gwIt("deleting the context removes authorization for its workspaces", h.identityContextDelete)
}

func (h *gwHarness) identityRename(ctx context.Context) {
	ws := h.newWorkspace(ctx, "gw-rename-old")
	key := newGwKey()
	g := h.grant(ctx, ws, key, "rename")
	framework.ExpectNoError(h.f.DevsyStop(ctx, ws.id))
	framework.ExpectNoError(h.f.DevsyRename(ctx, "gw-rename-old", "gw-rename-new"))
	ginkgo.DeferCleanup(func(c context.Context) { _ = h.f.CleanupWorkspace(c, "gw-rename-new") })
	renamed, err := h.f.FindWorkspace(ctx, "gw-rename-new")
	framework.ExpectNoError(err)
	gomega.Expect(renamed.UID).To(gomega.Equal(ws.uid), "a rename keeps the workspace UID")
	// Rename removes the docker container. The owner brings it back, and the
	// gateway only ever resumes it.
	h.up(ctx, &gwWorkspace{id: "gw-rename-new", dir: ws.dir})

	res := h.client(key).run(ctx, g.ID, "id -u")

	gomega.Expect(res.err).NotTo(gomega.HaveOccurred(), res.stderr)
	gomega.Expect(strings.TrimSpace(res.stdout)).To(gomega.Equal("1234"))
	gomega.Expect(h.grantState(ctx, g.ID)).To(gomega.Equal("active"))
	// The worker's next reconcile pass refreshes the cached display name.
	gomega.Eventually(func() string { return h.grantWorkspaceID(ctx, g.ID) }).
		WithTimeout(gwLongWait).WithPolling(time.Second).Should(gomega.Equal("gw-rename-new"))
}

func (h *gwHarness) identityDeleteRecreate(ctx context.Context) {
	ws := h.newWorkspace(ctx, "gw-recreate")
	key := newGwKey()
	g := h.grant(ctx, ws, key, "recreate")
	ok := h.client(key).run(ctx, g.ID, "id -u")
	gomega.Expect(ok.err).NotTo(gomega.HaveOccurred(), ok.stderr)
	framework.ExpectNoError(h.f.DevsyWorkspaceDelete(ctx, ws.id))
	before, err := h.f.DevsyListParsed(ctx)
	framework.ExpectNoError(err)

	gone := h.client(key).run(ctx, g.ID, "true")

	gomega.Expect(gone.err).To(gomega.HaveOccurred())
	gomega.Expect(gone.stdout).To(gomega.BeEmpty())
	gomega.Expect(ws.containers(ctx)).To(gomega.BeEmpty(), "a denied connection creates nothing")
	after, err := h.f.DevsyListParsed(ctx)
	framework.ExpectNoError(err)
	gomega.Expect(after).To(gomega.HaveLen(len(before)), "no workspace record appears")
	gomega.Eventually(func() string { return h.grantState(ctx, g.ID) }).
		WithTimeout(gwShortWait).WithPolling(gwPollEvery).Should(gomega.Equal("revoked"))

	again := h.newWorkspace(ctx, "gw-recreate")
	gomega.Expect(again.uid).NotTo(gomega.Equal(ws.uid), "the new workspace has a new UID")
	old := h.client(key).run(ctx, g.ID, "true")
	gomega.Expect(old.err).
		To(gomega.HaveOccurred(), "the old grant must not reach the new workspace")
	fresh := h.grant(ctx, again, key, "recreate-again")
	gomega.Expect(fresh.ID).NotTo(gomega.Equal(g.ID))
	works := h.client(key).run(ctx, fresh.ID, "id -u")
	gomega.Expect(works.err).NotTo(gomega.HaveOccurred(), works.stderr)
}

func (h *gwHarness) identityContextDelete(ctx context.Context) {
	name := h.newContext(ctx)
	dir := framework.CopyTestdataNoChdir(gwFixture)
	framework.ExpectNoError(h.f.DevsyUp(ctx, dir, "--id", "gw-ctx-ws", gwContextFlag, name))
	ws := &gwWorkspace{id: "gw-ctx-ws", uid: h.uidIn(ctx, "gw-ctx-ws", name)}
	// Deleting a context removes neither its containers nor their agent volume.
	// These are ours, found by the UID of the record this spec created.
	ginkgo.DeferCleanup(func(c context.Context) {
		gwRemoveContainersOf(c, ws)
		_, _ = gwDocker(c, "volume", "rm", "devsy-agent-"+ws.uid)
	})
	key := newGwKey()
	g := h.grantWith(ctx, key, gwGrant{workspace: ws.id, label: "context", context: name})
	ok := h.client(key).run(ctx, g.ID, "id -u")
	gomega.Expect(ok.err).NotTo(gomega.HaveOccurred(), ok.stderr)

	framework.ExpectNoError(h.f.DevsyContextDelete(ctx, name))

	gomega.Eventually(func() string { return h.grantState(ctx, g.ID) }).
		WithTimeout(gwShortWait).WithPolling(gwPollEvery).Should(gomega.Equal("revoked"))
	denied := h.client(key).run(ctx, g.ID, "true")
	gomega.Expect(denied.err).To(gomega.HaveOccurred())
	gomega.Expect(denied.stdout).To(gomega.BeEmpty())
}

// newContext creates a context with the docker provider and puts the default
// context back, because `context create` makes the new one the default. The
// context is deleted at the end of the spec if the spec did not delete it.
func (h *gwHarness) newContext(ctx context.Context) string {
	ginkgo.GinkgoHelper()
	name := "gw-ctx-" + gwRandom(3)
	framework.ExpectNoError(h.f.DevsyContextCreate(ctx, name))
	ginkgo.DeferCleanup(func(c context.Context) {
		_ = h.f.DevsyContextUse(c, "default")
		_ = h.f.DevsyContextDelete(c, name)
	})
	framework.ExpectNoError(h.f.DevsyContextUse(ctx, "default"))
	framework.ExpectNoError(h.f.DevsyProviderAdd(ctx, "docker", gwContextFlag, name))
	framework.ExpectNoError(h.f.ExecCommandStdout(ctx,
		[]string{"provider", "use", "docker", gwContextFlag, name}))

	return name
}
