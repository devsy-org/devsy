package down

import (
	"context"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/random"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("Docker attachment lifecycle", ginkgo.Label("down"), func() {
	ginkgo.It("rejects a reused name until the original returns", func(ctx context.Context) {
		ws := newAttachment(ctx)
		ws.replaceName(ctx)
		_, err := ws.client.DevsyStatus(ctx, ws.name)
		gomega.Expect(err).To(gomega.HaveOccurred())
		folder, err := ws.client.DevsyStatus(ctx, ws.name, "--container-status=false")
		framework.ExpectNoError(err)
		gomega.Expect(folder.State).To(gomega.Equal("Running"))
		gomega.Expect(ws.client.DevsyStop(ctx, ws.name)).To(gomega.HaveOccurred())
		gomega.Expect(ws.client.DevsyWorkspaceDelete(ctx, ws.name)).To(gomega.HaveOccurred())
		expectLabelRunning(ctx, ws.owner)
		expectLabelRunning(ctx, ws.peer)
		labelDocker(ctx, "stop", ws.peer)
		gomega.Expect(ws.client.DevsyUp(ctx, ws.name, noDaemonFlag)).To(gomega.HaveOccurred())
		expectAttachmentStopped(ctx, ws.peer)
		labelDocker(ctx, "rename", ws.peer, ws.name+"-other")
		labelDocker(ctx, "rename", ws.owner, ws.name)
		ws.expectStatus(ctx, "Running")
		framework.ExpectNoError(ws.client.DevsyStop(ctx, ws.name))
		expectAttachmentStopped(ctx, ws.owner)
		framework.ExpectNoError(ws.client.DevsyUp(ctx, ws.name, noDaemonFlag))
		expectLabelRunning(ctx, ws.owner)
		framework.ExpectNoError(ws.client.DevsyWorkspaceDelete(ctx, ws.name))
		expectAttachmentStopped(ctx, ws.owner)
		expectAttachmentStopped(ctx, ws.peer)
	}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

	ginkgo.It("does not reattach by name after losing the result", func(ctx context.Context) {
		ws := newAttachment(ctx)
		ws.replaceName(ctx)
		labelDocker(ctx, "stop", ws.peer)
		dir, err := provider.GetWorkspaceDir(pkgconfig.DefaultContext, ws.name)
		framework.ExpectNoError(err)
		result := filepath.Join(dir, provider.WorkspaceResultFile)
		backup := result + ".saved"
		framework.ExpectNoError(os.Rename(result, backup))
		for range 2 {
			gomega.Expect(ws.client.DevsyUp(ctx, ws.name, noDaemonFlag)).To(gomega.HaveOccurred())
			expectAttachmentStopped(ctx, ws.peer)
			expectLabelRunning(ctx, ws.owner)
			gomega.Expect(result).NotTo(gomega.BeAnExistingFile())
		}
		framework.ExpectNoError(os.Rename(backup, result))
		labelDocker(ctx, "rename", ws.peer, ws.name+"-other")
		labelDocker(ctx, "rename", ws.owner, ws.name)
		framework.ExpectNoError(ws.client.DevsyUp(ctx, ws.name, noDaemonFlag))
		ws.expectStatus(ctx, "Running")
		expectAttachmentStopped(ctx, ws.peer)
	}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

	ginkgo.It("discards only the stale record on forced deletion", func(ctx context.Context) {
		ws := newAttachment(ctx)
		ws.replaceName(ctx)
		framework.ExpectNoError(ws.client.DevsyWorkspaceDelete(ctx, ws.name, "--force"))
		_, err := ws.client.FindWorkspace(ctx, ws.name)
		gomega.Expect(err).To(gomega.HaveOccurred())
		expectLabelRunning(ctx, ws.owner)
		expectLabelRunning(ctx, ws.peer)
	}, ginkgo.SpecTimeout(framework.TimeoutModerate()))
})

type attachment struct {
	labelWorkspace
	owner string
}

func newAttachment(ctx context.Context) *attachment {
	name := "attached-" + random.String(12)
	ws := &attachment{labelWorkspace: newLabelWorkspace(name, "devsy.down.test="+name)}
	ws.owner = ws.run(ctx)
	framework.ExpectNoError(
		ws.client.DevsyUp(ctx, name, "--source", "container:"+name, noDaemonFlag),
	)
	ws.expectStatus(ctx, "Running")
	return ws
}

func (ws *attachment) run(ctx context.Context) string {
	return labelDocker(ctx, "run", "-d", "--network=none", "--name", ws.name, "--label", ws.label,
		"--stop-timeout", "1", labelTestImage, "sleep", "infinity")
}

func (ws *attachment) replaceName(ctx context.Context) {
	labelDocker(ctx, "rename", ws.owner, ws.name+"-original")
	ws.peer = ws.run(ctx)
}

func expectAttachmentStopped(ctx context.Context, id string) {
	gomega.Expect(labelDocker(ctx, "inspect", "--format", "{{.State.Status}}", id)).
		To(gomega.Equal("exited"))
}
