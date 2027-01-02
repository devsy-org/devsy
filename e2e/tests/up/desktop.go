package up

import (
	"context"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe(
	"virtual desktop of docker workspaces",
	ginkgo.Label("up-provider-docker"),
	func() {
		ginkgo.It("starts a desktop that takes input and serves its viewer",
			func(ctx context.Context) {
				initialDir, err := os.Getwd()
				framework.ExpectNoError(err)
				f, err := framework.SetupDockerProvider(
					filepath.Join(initialDir, "bin"),
					dockerValue,
				)
				framework.ExpectNoError(err)
				tempDir, err := setupWorkspace("tests/up/testdata/docker-desktop", initialDir, f)
				framework.ExpectNoError(err)
				framework.ExpectNoError(f.DevsyUp(ctx, tempDir, "--desktop"))

				gomega.Eventually(func(g gomega.Gomega) {
					out, err := f.DevsySSH(ctx, tempDir,
						"devsy-desktop size && devsy-desktop click 10 10 && "+
							"devsy-desktop screenshot | head -c 4 | tail -c 3 && echo && "+
							"curl -fsS http://127.0.0.1:14500/vnc.html | grep -c noVNC")
					g.Expect(err).NotTo(gomega.HaveOccurred())
					g.Expect(out).To(gomega.ContainSubstring("1440x900"))
					g.Expect(out).To(gomega.ContainSubstring("PNG"))
				}).WithContext(ctx).Should(gomega.Succeed())
			}, ginkgo.SpecTimeout(framework.TimeoutModerate()))
	},
)
