package isolation

import (
	"context"
	"encoding/json"
	"os"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type host struct {
	OS     string `json:"os"`
	Ready  bool   `json:"ready"`
	Reason string `json:"reason"`
}

type report struct {
	Host   host `json:"host"`
	Strong bool `json:"strong"`
}

var _ = ginkgo.Describe(
	"devsy isolation test suite",
	ginkgo.Label("isolation"),
	func() {
		ginkgo.It(
			"reports the computer and refuses strong isolation on a container provider",
			ginkgo.SpecTimeout(framework.TimeoutShort()),
			func(ctx context.Context) {
				initialDir, err := os.Getwd()
				framework.ExpectNoError(err)
				f := framework.NewDefaultFramework(initialDir + "/bin")
				_ = f.DevsyProviderAddDocker(ctx, "docker")
				framework.ExpectNoError(f.DevsyProviderUse(ctx, "docker"))

				stdout, stderr, err := f.ExecCommandCapture(ctx,
					[]string{"isolation", "check", "--result-format", "json"})
				framework.ExpectNoError(err, stderr)
				var checked report
				framework.ExpectNoError(json.Unmarshal([]byte(stdout), &checked), stdout)
				gomega.Expect(checked.Host.OS).NotTo(gomega.BeEmpty())
				gomega.Expect(checked.Host.Ready).To(gomega.Equal(checked.Host.Reason == ""))
				gomega.Expect(checked.Strong).To(gomega.BeFalse())

				stdout, stderr, err = f.ExecCommandCapture(ctx, []string{
					"workspace", "up", ginkgo.GinkgoT().TempDir(), "--id", "isolation-e2e",
					"--provider", "docker", "--isolation", "strong", "--ide", "none", "--trust",
				})
				gomega.Expect(err).To(gomega.HaveOccurred())
				gomega.Expect(stdout + stderr).To(
					gomega.ContainSubstring("does not run workspaces in a microVM"))

				workspaces, err := f.DevsyListParsed(ctx)
				framework.ExpectNoError(err)
				for _, workspace := range workspaces {
					gomega.Expect(workspace.ID).NotTo(gomega.Equal("isolation-e2e"))
				}
			},
		)
	},
)
