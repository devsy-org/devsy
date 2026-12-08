package ssh

import (
	"context"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const gwUnknownGrant = "g-00000000000000000000000000000000"

// requireNoStart asserts the workspace container stayed stopped and unchanged
// during a short window, for a spec whose connection must have been denied.
func (h *gwHarness) requireNoStart(ctx context.Context, ws *gwWorkspace, container string) {
	ginkgo.GinkgoHelper()
	gomega.Consistently(func() []string {
		return []string{ws.state(ctx), strings.Join(ws.containers(ctx), ",")}
	}).WithTimeout(6 * time.Second).WithPolling(gwPollEvery).
		Should(gomega.Equal([]string{"exited", container}))
}

func gwStoppedSpecs(h *gwHarness) {
	gwIt(
		"an authorized connection starts the existing stopped container and reuses it",
		h.stoppedStartsExisting,
	)
	gwIt(
		"a wrong key, an unknown or revoked grant and a disabled workspace never start the container",
		h.stoppedDeniedNeverStarts,
	)
	gwIt(
		"a connection to a workspace whose container is gone is denied and creates nothing",
		h.stoppedMissingNeverCreated,
	)
}

func (h *gwHarness) stoppedStartsExisting(ctx context.Context) {
	key := newGwKey()
	g := h.grant(ctx, h.wsL, key, "stopped")
	container := h.wsL.container(ctx)
	records, err := h.f.DevsyListParsed(ctx)
	framework.ExpectNoError(err)
	framework.ExpectNoError(h.f.DevsyStop(ctx, h.wsL.id))
	gomega.Expect(h.wsL.state(ctx)).To(gomega.Equal("exited"))

	res := h.client(key).run(ctx, g.ID, "id -u; cat ~/marker")

	gomega.Expect(res.err).NotTo(gomega.HaveOccurred(), res.stderr)
	gomega.Expect(strings.Fields(res.stdout)).To(gomega.Equal([]string{"1234", h.wsL.marker}))
	gomega.Expect(h.wsL.containers(ctx)).To(gomega.Equal([]string{container}),
		"the start reuses the one container; nothing is created")
	gomega.Expect(h.wsL.state(ctx)).To(gomega.Equal("running"))
	after, err := h.f.DevsyListParsed(ctx)
	framework.ExpectNoError(err)
	gomega.Expect(after).To(gomega.HaveLen(len(records)))
}

func (h *gwHarness) stoppedDeniedNeverStarts(ctx context.Context) {
	key, stranger, revokedKey := newGwKey(), newGwKey(), newGwKey()
	g := h.grant(ctx, h.wsL, key, "no-start")
	revoked := h.grant(ctx, h.wsL, revokedKey, "revoked-before-use")
	h.revoke(ctx, revoked.ID)
	container := h.wsL.container(ctx)
	framework.ExpectNoError(h.f.DevsyStop(ctx, h.wsL.id))
	gomega.Expect(h.wsL.state(ctx)).To(gomega.Equal("exited"))

	denied := map[string]gwResult{
		"wrong key":        h.client(stranger).run(ctx, g.ID, "true"),
		"unknown grant":    h.client(key).run(ctx, gwUnknownGrant, "true"),
		"not a grant name": h.client(key).run(ctx, gwUser, "true"),
		"revoked grant":    h.client(revokedKey).run(ctx, revoked.ID, "true"),
		"key query probe":  {err: h.probeKeyQuery(g.ID, key)},
	}
	_, err := h.gw(ctx, "disable", h.wsL.id)
	framework.ExpectNoError(err)
	denied["workspace disabled"] = h.client(key).run(ctx, g.ID, "true")

	for name, res := range denied {
		gomega.Expect(res.err).To(gomega.HaveOccurred(), name)
		gomega.Expect(res.stdout).To(gomega.BeEmpty(), name)
	}
	h.requireNoStart(ctx, h.wsL, container)

	// Control: once the workspace is enabled again, the valid grant starts it.
	h.enable(ctx, h.wsL.id)
	ok := h.client(key).run(ctx, g.ID, "id -u")
	gomega.Expect(ok.err).NotTo(gomega.HaveOccurred(), ok.stderr)
	gomega.Expect(strings.TrimSpace(ok.stdout)).To(gomega.Equal("1234"))
}

func (h *gwHarness) stoppedMissingNeverCreated(ctx context.Context) {
	key := newGwKey()
	g := h.grant(ctx, h.wsL, key, "missing-container")
	framework.ExpectNoError(h.f.DevsyStop(ctx, h.wsL.id))
	// The container is this suite's own: it belongs to the workspace record
	// created in setup, found by that record's UID.
	gwRemoveContainersOf(ctx, h.wsL)
	records, err := h.f.DevsyListParsed(ctx)
	framework.ExpectNoError(err)

	res := h.client(key).run(ctx, g.ID, "true")

	gomega.Expect(res.err).To(gomega.HaveOccurred())
	gomega.Expect(res.stdout).To(gomega.BeEmpty())
	gomega.Consistently(func() []string { return h.wsL.containers(ctx) }).
		WithTimeout(8*time.Second).WithPolling(gwPollEvery).Should(gomega.BeEmpty(),
		"a denied connection must not create a container")
	after, err := h.f.DevsyListParsed(ctx)
	framework.ExpectNoError(err)
	gomega.Expect(after).To(gomega.HaveLen(len(records)), "no workspace record appears")

	// The owner can still bring it back; the grant then works again.
	h.up(ctx, h.wsL)
	back := h.client(key).run(ctx, g.ID, "id -u")
	gomega.Expect(back.err).NotTo(gomega.HaveOccurred(), back.stderr)
}
