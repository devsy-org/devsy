package down

import (
	"context"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/pkg/random"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const recreateFlag = "--recreate"

var _ = ginkgo.Describe("custom label restart", ginkgo.Label("down"), func() {
	ginkgo.It("keeps the stopped container until the original labels are supplied",
		ginkgo.SpecTimeout(framework.TimeoutModerate()), verifyRestartLabels)
	ginkgo.It("refuses a second workspace and restarts only the owner beside a newer peer",
		ginkgo.SpecTimeout(framework.TimeoutModerate()), verifyOwnerIsolation)
	ginkgo.It("keeps the original default container when custom labels are added",
		ginkgo.SpecTimeout(framework.TimeoutModerate()), verifyDefaultIdentity)
})

func verifyRestartLabels(ctx context.Context) {
	folder := framework.CopyTestdataNoChdir("tests/down/testdata/docker")
	value := random.String(16)
	name := "restart-" + random.String(12)
	ws := newLabelWorkspace(name, "devsy.restart="+value)
	f := ws.client
	const empty = "devsy.empty="
	framework.ExpectNoError(f.DevsyUp(ctx, folder, "--id", name, noDaemonFlag,
		labelFlag, ws.label, labelFlag, empty))
	original := ws.containers(ctx)
	gomega.Expect(original).To(gomega.HaveLen(1))
	framework.ExpectNoError(f.DevsyStop(ctx, name))
	for _, flags := range [][]string{nil, {recreateFlag, labelFlag, "devsy.restart=changed", labelFlag, empty}} {
		args := []string{workspaceCommand, "up", name, "--ide", "none", "--trust", noDaemonFlag}
		out, stderr, err := f.ExecCommandCapture(ctx, append(args, flags...))
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(out + stderr).To(gomega.ContainSubstring(labelFlag))
		gomega.Expect(out + stderr).NotTo(gomega.ContainSubstring(value))
		ws.expectStatus(ctx, "Stopped")
		gomega.Expect(ws.containers(ctx)).To(gomega.Equal(original))
	}
	framework.ExpectNoError(
		f.DevsyUp(ctx, name, noDaemonFlag, labelFlag, empty, labelFlag, ws.label),
	)
	expectLabelRunning(ctx, original[0])
	framework.ExpectNoError(f.DevsyWorkspaceDelete(ctx, name))
	gomega.Expect(ws.containers(ctx)).To(gomega.BeEmpty())
}

func verifyOwnerIsolation(ctx context.Context) {
	folder := framework.CopyTestdataNoChdir("tests/down/testdata/docker")
	other := framework.CopyTestdataNoChdir("tests/down/testdata/docker")
	ws := startLabelWorkspace(ctx, folder, "owner-"+random.String(12))
	f := ws.client
	framework.ExpectNoError(f.DevsyStop(ctx, ws.name))
	original := labelDocker(ctx, "ps", "-aq", "--no-trunc", "--filter", "label="+ws.label,
		"--filter", "status=exited")
	gomega.Expect(original).NotTo(gomega.BeEmpty())
	stamp := func() string {
		return labelDocker(ctx, "inspect", "--format", "{{.State.StartedAt}}", original)
	}
	before := stamp()
	for _, extra := range [][]string{nil, {recreateFlag}} {
		name := "other-" + random.String(12)
		ginkgo.DeferCleanup(f.DevsyWorkspaceDelete, name, "--force")
		args := []string{"--id", name, noDaemonFlag, labelFlag, ws.label}
		out, stderr, err := f.DevsyUpStreams(ctx, other, append(args, extra...)...)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(out + stderr).To(gomega.ContainSubstring("no matching container belongs"))
		framework.ExpectNoError(f.DevsyWorkspaceDelete(ctx, name, "--force"))
		gomega.Expect(stamp()).To(gomega.Equal(before))
		ws.expectStatus(ctx, "Stopped")
		ws.expectOnlyOwnerAndPeer(ctx, original)
	}
	framework.ExpectNoError(f.DevsyUp(ctx, ws.name, noDaemonFlag, labelFlag, ws.label))
	expectLabelRunning(ctx, original)
	framework.ExpectNoError(f.DevsyWorkspaceDelete(ctx, ws.name))
	ws.expectOnlyPeer(ctx)
}

func (ws labelWorkspace) expectOnlyOwnerAndPeer(ctx context.Context, owner string) {
	gomega.Expect(ws.containers(ctx)).To(gomega.ConsistOf(owner, ws.peer))
	expectLabelRunning(ctx, ws.peer)
}

func verifyDefaultIdentity(ctx context.Context) {
	folder := framework.CopyTestdataNoChdir("tests/down/testdata/docker")
	name := "default-" + random.String(12)
	ws := newLabelWorkspace(name, "devsy.extra="+name)
	f := ws.client
	framework.ExpectNoError(f.DevsyUp(ctx, folder, "--id", name, noDaemonFlag))
	workspace, err := f.FindWorkspace(ctx, name)
	framework.ExpectNoError(err)
	original := labelDocker(
		ctx,
		"ps",
		"-q",
		"--no-trunc",
		"--filter",
		"label=dev.containers.id="+workspace.UID,
	)
	gomega.Expect(original).NotTo(gomega.BeEmpty())
	framework.ExpectNoError(f.DevsyStop(ctx, name))
	out, stderr, err := f.DevsyUpStreams(ctx, name, noDaemonFlag, recreateFlag, labelFlag, ws.label)
	gomega.Expect(err).To(gomega.HaveOccurred())
	gomega.Expect(out + stderr).To(gomega.ContainSubstring(labelFlag))
	gomega.Expect(ws.containers(ctx)).To(gomega.BeEmpty())
	ws.expectStatus(ctx, "Stopped")
	framework.ExpectNoError(f.DevsyUp(ctx, name, noDaemonFlag))
	expectLabelRunning(ctx, original)
	framework.ExpectNoError(f.DevsyWorkspaceDelete(ctx, name))
	gomega.Expect(labelDocker(ctx, "ps", "-aq", "--filter", "id="+original)).To(gomega.BeEmpty())
}
