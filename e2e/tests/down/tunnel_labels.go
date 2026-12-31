package down

import (
	"context"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/pkg/random"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("custom label SSH", ginkgo.Label("down"), func() {
	ginkgo.It("connects and resumes only the saved container beside a matching peer",
		ginkgo.SpecTimeout(framework.TimeoutModerate()), verifyTunnelOwner)
})

func verifyTunnelOwner(ctx context.Context) {
	folder := framework.CopyTestdataNoChdir("tests/down/testdata/docker")
	ws := startLabelWorkspace(ctx, folder, "tunnel-"+random.String(12))
	ids := ws.containers(ctx)
	owner := ids[0]
	if owner == ws.peer {
		owner = ids[1]
	}
	labelDocker(ctx, "exec", owner, "sh", "-c", "echo owner >/tmp/tunnel-owner")
	noStart := []string{
		names.Workspace, "ssh", ws.name, "--command", "cat /tmp/tunnel-owner", "--no-start",
	}
	out, stderr, err := ws.client.ExecCommandCapture(ctx, noStart)
	framework.ExpectNoError(err, stderr)
	gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("owner"))
	ws.expectStatus(ctx, "Running")
	framework.ExpectNoError(ws.client.DevsyStop(ctx, ws.name))
	_, _, err = ws.client.ExecCommandCapture(ctx, noStart)
	gomega.Expect(err).To(gomega.HaveOccurred())
	ws.expectStatus(ctx, "Stopped")
	out, err = ws.client.DevsySSHOnce(ctx, ws.name, "cat /tmp/tunnel-owner")
	framework.ExpectNoError(err)
	gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("owner"))
	ws.expectOnlyOwnerAndPeer(ctx, owner)
	expectLabelRunning(ctx, owner)
	labelDocker(ctx, "rm", "-fv", owner)
	_, err = ws.client.DevsySSHOnce(ctx, ws.name, "true")
	gomega.Expect(err).To(gomega.HaveOccurred())
	ws.expectStatus(ctx, "NotFound")
	ws.expectOnlyPeer(ctx)
}
