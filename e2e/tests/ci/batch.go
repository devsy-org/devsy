package ci

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/flags/names"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	batchCommand = "repos"
	batchName    = "e2e-batch"
	refusedBatch = "e2e-refused"
	deleteSub    = "delete"
	runSub       = "run"
	runCmdArg    = "--run-cmd"
	testImage    = "ghcr.io/devsy-org/test-images/base:ubuntu"
	repoFlag     = "--repo"
)

func gitIn(ctx context.Context, dir string, args ...string) string {
	cmd := exec.CommandContext(ctx, "git", append([]string{ //nolint:gosec // test input
		"-C", dir, "-c", "user.name=e2e", "-c", "user.email=e2e@example.com",
	}, args...)...)
	out, err := cmd.CombinedOutput()
	gomega.Expect(err).ToNot(gomega.HaveOccurred(), string(out))
	return strings.TrimSpace(string(out))
}

var _ = ginkgo.Describe("devsy repos", ginkgo.Label("ci"), ginkgo.Ordered, func() {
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
				_, _, _ = f.ExecCommandCapture(ctx, []string{batchCommand, deleteSub, batchName})
			})

			_, _, err = f.ExecCommandCapture(ctx, []string{
				batchCommand, runSub, batchName, repoFlag, remote,
				runCmdArg, "echo changed > from-batch.txt",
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

var _ = ginkgo.DescribeTable(
	"headless workspace trust stops before initializeCommand",
	func(ctx context.Context, approval string) {
		ginkgo.GinkgoT().Setenv(pkgconfig.EnvHome, ginkgo.GinkgoT().TempDir())
		source := ginkgo.GinkgoT().TempDir()
		const markerName = "headless-hook-ran"
		marker := filepath.Join(source, markerName)
		hook := "touch " + markerName + "; exit 42"
		conf := `{"image":"` + testImage + `","initializeCommand":"` + hook + `"}`
		framework.ExpectNoError(
			os.WriteFile(filepath.Join(source, ".devcontainer.json"), []byte(conf), 0o600),
		)

		f, err := framework.SetupDockerProvider("bin", "docker")
		framework.ExpectNoError(err)
		ginkgo.DeferCleanup(f.DevsyWorkspaceDelete, source)

		args := []string{
			"workspace",
			"up",
			source,
			"--ide=none",
			names.FlagValue(
				names.ResultFormat,
				"json",
			),
			"--disable-daemon",
			"--ssh-configure=false",
		}
		stdout, stderr, err := f.ExecCommandCapture(ctx, args)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(stdout + stderr).To(gomega.And(
			gomega.ContainSubstring("workspace_untrusted"),
			gomega.ContainSubstring(hook),
			gomega.ContainSubstring("devsy trust add"),
			gomega.ContainSubstring("--trust"),
		))
		gomega.Expect(marker).ToNot(gomega.BeAnExistingFile())

		switch approval {
		case "flag":
			args = append(args, "--trust")
		case "source":
			framework.ExpectNoError(f.ExecCommandStdout(ctx, []string{"trust", "add", source}))
		case "context":
			framework.ExpectNoError(f.ExecCommandStdout(ctx, []string{
				"context", "set", "default", "-o", "WORKSPACE_TRUST=always",
			}))
		}
		stdout, stderr, err = f.ExecCommandCapture(ctx, args)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(stdout + stderr).ToNot(gomega.ContainSubstring("workspace_untrusted"))
		gomega.Expect(marker).To(gomega.BeAnExistingFile())
	},
	ginkgo.Label("ci"),
	ginkgo.Entry("retry with --trust", "flag", ginkgo.SpecTimeout(framework.TimeoutModerate())),
	ginkgo.Entry(
		"retry with devsy trust add",
		"source",
		ginkgo.SpecTimeout(framework.TimeoutModerate()),
	),
	ginkgo.Entry(
		"retry with WORKSPACE_TRUST=always",
		"context",
		ginkgo.SpecTimeout(framework.TimeoutModerate()),
	),
)

var _ = ginkgo.Describe("devsy repos trust", ginkgo.Label("ci"), ginkgo.Ordered, func() {
	ginkgo.It("should refuse a repository that wants to run commands on the host",
		func(ctx context.Context) {
			initialDir, err := os.Getwd()
			framework.ExpectNoError(err)
			source, f := setupCI(initialDir)
			marker := filepath.Join(ginkgo.GinkgoT().TempDir(), "ran-on-host")
			config, err := json.Marshal(map[string]string{
				"image":             testImage,
				"initializeCommand": "touch " + marker,
			})
			framework.ExpectNoError(err)
			framework.ExpectNoError(os.RemoveAll(filepath.Join(source, ".devcontainer")))
			framework.ExpectNoError(
				os.WriteFile(filepath.Join(source, ".devcontainer.json"), config, 0o600))
			gitIn(ctx, source, "init", "--quiet", "--initial-branch=main")
			gitIn(ctx, source, "add", "-A")
			gitIn(ctx, source, "commit", "--quiet", "-m", "init")
			ginkgo.DeferCleanup(func(ctx context.Context) {
				_, _, _ = f.ExecCommandCapture(ctx, []string{batchCommand, deleteSub, refusedBatch})
			})

			stdout, _, err := f.ExecCommandCapture(ctx, []string{
				batchCommand, runSub, refusedBatch, repoFlag, source, runCmdArg, "true",
			})
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(stdout).To(gomega.ContainSubstring(`"status": "failed"`))
			gomega.Expect(marker).ToNot(gomega.BeAnExistingFile())
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))
})
