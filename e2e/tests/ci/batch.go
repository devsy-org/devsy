package ci

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	batchCommand = "batch"
	batchName    = "e2e-batch"
)

func gitIn(ctx context.Context, dir string, args ...string) string {
	cmd := exec.CommandContext(ctx, "git", append([]string{ //nolint:gosec // test input
		"-C", dir, "-c", "user.name=e2e", "-c", "user.email=e2e@example.com",
	}, args...)...)
	out, err := cmd.CombinedOutput()
	gomega.Expect(err).ToNot(gomega.HaveOccurred(), string(out))
	return strings.TrimSpace(string(out))
}

var _ = ginkgo.Describe("devsy batch", ginkgo.Label("ci"), ginkgo.Ordered, func() {
	ginkgo.It("should change a repository in its own workspace and push after --yes",
		func(ctx context.Context) {
			initialDir, err := os.Getwd()
			framework.ExpectNoError(err)
			source, f := setupCI(initialDir)
			gitIn(ctx, source, "init", "--quiet", "--initial-branch=main")
			gitIn(ctx, source, "add", "-A")
			gitIn(ctx, source, "commit", "--quiet", "-m", "init")
			remote := filepath.Join(ginkgo.GinkgoT().TempDir(), "remote.git")
			gitIn(ctx, source, "clone", "--quiet", "--bare", ".", remote)
			for _, name := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
				ginkgo.GinkgoT().Setenv(name, "e2e")
			}
			for _, name := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
				ginkgo.GinkgoT().Setenv(name, "e2e@example.com")
			}
			ginkgo.DeferCleanup(func(ctx context.Context) {
				_, _, _ = f.ExecCommandCapture(ctx, []string{batchCommand, "delete", batchName})
			})

			_, _, err = f.ExecCommandCapture(ctx, []string{
				batchCommand, "run", batchName, "--repo", remote,
				"--run-cmd", "echo changed > from-batch.txt",
				"--test-cmd", "grep -q changed from-batch.txt",
			})
			framework.ExpectNoError(err)

			diff, _, err := f.ExecCommandCapture(ctx, []string{
				batchCommand, "diff", batchName, resultFormatPlainFlag,
			})
			framework.ExpectNoError(err)
			gomega.Expect(diff).To(gomega.ContainSubstring("+changed"))
			gomega.Expect(gitIn(ctx, remote, "branch", "--list", "devsy/*")).To(gomega.BeEmpty())

			_, _, err = f.ExecCommandCapture(ctx, []string{
				batchCommand, "publish", batchName, "--yes",
			})
			framework.ExpectNoError(err)
			gomega.Expect(gitIn(ctx, remote, "show", "devsy/"+batchName+":from-batch.txt")).
				To(gomega.Equal("changed"))
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))
})
