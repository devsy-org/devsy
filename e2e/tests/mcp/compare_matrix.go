package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	matrixTool       = "compare_matrix"
	matrixName       = "mcp-matrix"
	matrixCandidate  = "writer"
	matrixDocker     = "docker"
	matrixAlternate  = "matrix-alternate"
	argCandidate     = "candidate"
	matrixAgentCmd   = "agent"
	matrixCompareCmd = "compare"
)

type matrixComparison struct {
	framework *framework.Framework
	source    string
}

var _ = ginkgo.Describe("MCP comparison matrix", ginkgo.Label("mcp"), func() {
	ginkgo.It("checks the exact reviewed tree on two named providers without keeping the change",
		func(ctx context.Context) {
			fixture := prepareMatrixComparison(ctx)
			f := fixture.framework
			client, err := f.StartMCPServer(ctx)
			framework.ExpectNoError(err)
			defer func() { _ = client.Close() }()
			before := matrixWorkspaceList(ctx, f)
			diff, failed, err := client.CallTool(ctx, "compare_diff", map[string]any{
				argName: matrixName, argCandidate: matrixCandidate,
			})
			framework.ExpectNoError(err)
			gomega.Expect(failed).To(gomega.BeFalse())
			gomega.Expect(diff["diff"]).To(gomega.ContainSubstring("+reviewed"))
			tree, ok := diff["tree"].(string)
			gomega.Expect(ok).To(gomega.BeTrue())
			checkRejectedMatrixCalls(ctx, client, tree)
			gomega.Expect(matrixWorkspaceList(ctx, f)).To(gomega.Equal(before))
			checkMatrixReport(ctx, client, tree, true)
			checkMatrixReport(ctx, client, tree, false)
			gomega.Expect(matrixWorkspaceList(ctx, f)).To(gomega.Equal(before))
			gomega.Expect(matrixGit(ctx, fixture.source, "branch", "--list", "compare/*")).
				To(gomega.BeEmpty())
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))
})

func prepareMatrixComparison(ctx context.Context) matrixComparison {
	t := ginkgo.GinkgoT()
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	t.Setenv(config.EnvConfig, filepath.Join(home, "config.yaml"))
	t.Setenv(config.EnvDisableTelemetry, config.BoolTrue)
	source := framework.CopyTestdataNoChdir("tests/mcp/testdata/basic")
	matrixGit(ctx, source, "init", "--quiet")
	matrixGit(ctx, source, "config", "user.name", "Test")
	matrixGit(ctx, source, "config", "user.email", "test@example.com")
	matrixGit(ctx, source, "add", "-A")
	matrixGit(ctx, source, "commit", "--quiet", "-m", "initial tree")
	cwd, err := os.Getwd()
	framework.ExpectNoError(err)
	f := framework.NewDefaultFramework(filepath.Join(cwd, "bin"))
	framework.ExpectNoError(f.DevsyProviderAddDocker(ctx, matrixDocker))
	framework.ExpectNoError(
		f.DevsyProviderAdd(ctx, "--from-existing", matrixDocker, "--name", matrixAlternate),
	)
	ginkgo.DeferCleanup(f.DevsyProviderDelete, matrixDocker)
	ginkgo.DeferCleanup(f.DevsyProviderDelete, matrixAlternate)
	ginkgo.DeferCleanup(func(ctx context.Context) {
		_, _, err := f.ExecCommandCapture(
			ctx,
			[]string{matrixAgentCmd, matrixCompareCmd, "delete", matrixName, "--force"},
		)
		framework.ExpectNoError(err)
	})
	_, _, err = f.ExecCommandCapture(ctx, []string{
		matrixAgentCmd,
		matrixCompareCmd,
		"run",
		matrixName,
		"--source",
		source,
		"--provider",
		matrixDocker,
		"--task",
		"Write a result",
		"--agent",
		matrixCandidate + `=printf 'reviewed\n' > result.txt`,
	})
	framework.ExpectNoError(err)
	return matrixComparison{framework: f, source: source}
}

func matrixGit(ctx context.Context, dir string, args ...string) string {
	out, err := batch.GitOutput(ctx, batch.GitCall{Dir: dir}, append([]string{
		"-c", "commit.gpgsign=false",
	}, args...)...)
	framework.ExpectNoError(err)
	return strings.TrimSpace(out)
}

func matrixWorkspaceList(ctx context.Context, f *framework.Framework) string {
	out, _, err := f.ExecCommandCapture(
		ctx,
		[]string{"workspace", "list", "--skip-platform", "--result-format=json"},
	)
	framework.ExpectNoError(err)
	return out
}

func checkRejectedMatrixCalls(ctx context.Context, client *framework.MCPClient, tree string) {
	args := map[string]any{
		argName: matrixName, argCandidate: matrixCandidate, "require_tree": tree,
		"target_providers": []string{matrixDocker, matrixDocker}, "test_command": "true",
	}
	for _, message := range []string{"duplicate target provider", "no longer matches"} {
		out, failed, err := client.CallTool(ctx, matrixTool, args)
		framework.ExpectNoError(err)
		gomega.Expect(failed).To(gomega.BeTrue())
		gomega.Expect(out["message"]).To(gomega.ContainSubstring(message))
		gomega.Expect(out).NotTo(gomega.HaveKey("targets"))
		args["target_providers"] = []string{matrixDocker, matrixAlternate}
		args["require_tree"] = strings.Repeat("0", len(tree))
	}
}

func checkMatrixReport(ctx context.Context, client *framework.MCPClient, tree string, pass bool) {
	command := "grep -qx reviewed result.txt"
	if !pass {
		command += " && exit 7"
	}
	out, failed, err := client.CallTool(ctx, matrixTool, map[string]any{
		argName: matrixName, argCandidate: matrixCandidate, "require_tree": tree,
		"target_providers": []string{matrixAlternate, matrixDocker}, "test_command": command,
		"parallel": 2, "timeout_seconds": 180,
	})
	framework.ExpectNoError(err)
	gomega.Expect(failed).To(gomega.Equal(!pass))
	gomega.Expect(out).To(gomega.HaveKeyWithValue("tree", tree))
	gomega.Expect(out).To(gomega.HaveKeyWithValue("passed", pass))
	targets, ok := out["targets"].([]any)
	gomega.Expect(ok).To(gomega.BeTrue())
	gomega.Expect(targets).To(gomega.HaveLen(2))
	for i, provider := range []string{matrixAlternate, matrixDocker} {
		target := targets[i]
		gomega.Expect(target).To(gomega.HaveKeyWithValue("provider", provider))
		gomega.Expect(target).To(gomega.HaveKeyWithValue("ran", true))
		gomega.Expect(target).To(gomega.HaveKeyWithValue("passed", pass))
		gomega.Expect(target).To(gomega.HaveKeyWithValue("phase", "command"))
		gomega.Expect(target).To(gomega.HaveKeyWithValue("cleanup_failed", false))
		if pass {
			gomega.Expect(target).To(gomega.HaveKeyWithValue("outcome", "passed"))
			gomega.Expect(target).NotTo(gomega.HaveKey("reason"))
		} else {
			gomega.Expect(target).To(gomega.HaveKeyWithValue("outcome", "failed"))
			gomega.Expect(target).To(gomega.HaveKeyWithValue("reason", "command_failed"))
		}
	}
}
