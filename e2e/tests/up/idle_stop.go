package up

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe(
	"idle stop of docker workspaces",
	ginkgo.Label("up-provider-docker"),
	func() {
		ginkgo.It("stops an idle workspace and starts it again with its files",
			func(ctx context.Context) {
				initialDir, err := os.Getwd()
				framework.ExpectNoError(err)
				f, err := framework.SetupDockerProvider(
					filepath.Join(initialDir, "bin"),
					dockerValue,
				)
				framework.ExpectNoError(err)
				tempDir, err := setupWorkspace("tests/up/testdata/docker", initialDir, f)
				framework.ExpectNoError(err)
				framework.ExpectNoError(f.DevsyUp(
					ctx, tempDir, "--provider-option", "INACTIVITY_TIMEOUT=30s",
				))

				_, err = f.DevsySSH(ctx, tempDir, "echo kept > ~/idle-marker; sleep 45")
				framework.ExpectNoError(err)
				status, err := f.DevsyStatus(ctx, tempDir)
				framework.ExpectNoError(err)
				gomega.Expect(status.State).To(gomega.BeEquivalentTo(client.StatusRunning))

				gomega.Eventually(func(g gomega.Gomega) {
					current, err := f.DevsyStatus(ctx, tempDir)
					g.Expect(err).NotTo(gomega.HaveOccurred())
					g.Expect(current.State).To(gomega.BeEquivalentTo(client.StatusStopped))
				}).WithTimeout(2 * time.Minute).WithPolling(5 * time.Second).Should(gomega.Succeed())

				framework.ExpectNoError(f.DevsyUp(ctx, tempDir))
				out, err := f.DevsySSH(ctx, tempDir, "cat ~/idle-marker")
				framework.ExpectNoError(err)
				gomega.Expect(out).To(gomega.ContainSubstring("kept"))
			}, ginkgo.SpecTimeout(framework.TimeoutModerate()))
	},
)
