package down

import (
	"context"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/pkg/random"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("custom label restart", ginkgo.Label("down"), func() {
	ginkgo.It("keeps the stopped container until the original labels are supplied",
		ginkgo.SpecTimeout(framework.TimeoutModerate()), verifyRestartLabels)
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
	for _, flags := range [][]string{nil, {"--recreate", labelFlag, "devsy.restart=changed", labelFlag, empty}} {
		args := []string{"workspace", "up", name, "--ide", "none", "--trust", noDaemonFlag}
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
