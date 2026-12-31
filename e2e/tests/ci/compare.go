package ci

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/compare"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	compareCommand   = "compare"
	agentCommand     = "agent"
	agentFlag        = "--agent"
	compareName      = "e2e-compare"
	standIn          = "stand-in-agent.sh"
	placementFlag    = "--candidate-provider"
	alternateName    = "compare-alternate"
	comparisonDocker = "docker"
	dockerPlacement  = "--provider=docker"
	goodCandidate    = "good"
	brokenCandidate  = "broken"
)

type comparedCandidate struct {
	ID            string `json:"id"`
	Workspace     string `json:"workspace"`
	Provider      string `json:"provider"`
	Tree          string `json:"tree"`
	State         string `json:"state"`
	Tests         string `json:"tests"`
	Files         int    `json:"files"`
	WorkspaceKept bool   `json:"workspaceKept"`
}

func compared(ctx context.Context, f *framework.Framework) map[string]comparedCandidate {
	stdout, _, err := f.ExecCommandCapture(ctx, []string{
		agentCommand, compareCommand, "status", compareName, resultFormatJSONFlag,
	})
	framework.ExpectNoError(err)
	var state struct {
		Candidates []comparedCandidate `json:"candidates"`
	}
	framework.ExpectNoError(json.Unmarshal([]byte(stdout), &state))
	byID := map[string]comparedCandidate{}
	for _, candidate := range state.Candidates {
		byID[candidate.ID] = candidate
	}
	return byID
}

func comparisonWorkspaceProviders(ctx context.Context, f *framework.Framework) map[string]string {
	stdout, _, err := f.ExecCommandCapture(ctx, []string{
		"workspace", "list", "--skip-platform", resultFormatJSONFlag,
	})
	framework.ExpectNoError(err)
	var workspaces []provider.WorkspaceListEntry
	framework.ExpectNoError(json.Unmarshal([]byte(stdout), &workspaces))
	byID := make(map[string]string, len(workspaces))
	for _, ws := range workspaces {
		byID[ws.ID] = ws.Provider.Name
	}
	return byID
}

var _ = ginkgo.DescribeTable(
	"devsy agent compare rejects invalid placement before recording a run",
	ginkgo.Label("ci"),
	func(ctx context.Context, mappings []string, message string) {
		t := ginkgo.GinkgoT()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv(config.EnvHome, home)
		t.Setenv(config.EnvConfig, filepath.Join(home, "config.yaml"))
		t.Setenv(config.EnvDisableTelemetry, config.BoolTrue)
		args := []string{
			agentCommand, compareCommand, runSub, compareName,
			"--context=default", "--log-format=plain", resultFormatPlainFlag,
			"--task", "check placement", "--source", home, agentFlag, "try=true", "--tries=2",
		}
		for _, mapping := range mappings {
			args = append(args, placementFlag, mapping)
		}
		f := framework.NewDefaultFramework("bin")
		_, stderr, err := f.ExecCommandCapture(ctx, args)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(stderr).To(gomega.ContainSubstring(message))
		gomega.Expect(filepath.Join(home, "contexts", "default", "comparisons")).
			NotTo(gomega.BeADirectory())
	},
	ginkgo.Entry("missing separator", []string{"try-1"}, "expected candidate=provider"),
	ginkgo.Entry("empty candidate", []string{"=one"}, "expected candidate=provider"),
	ginkgo.Entry("empty provider", []string{"try-1="}, "expected candidate=provider"),
	ginkgo.Entry("invalid provider name", []string{"try-1=../one"}, "expected candidate=provider"),
	ginkgo.Entry("unknown candidate", []string{"try=one"}, `no candidate "try"`),
	ginkgo.Entry("unknown provider", []string{"try-1=one"}, `provider "one" is not installed`),
	ginkgo.Entry(
		"duplicate candidate",
		[]string{"try-1=one", "try-1=two"},
		"more than one provider mapping",
	),
)

func checkMatrix(ctx context.Context, f *framework.Framework, tree string) {
	before := comparisonWorkspaceProviders(ctx, f)
	args := []string{
		agentCommand, compareCommand, "matrix", compareName, goodCandidate,
		"--require-tree", tree, "--target-provider=docker", "--target-provider", alternateName,
		"--test-cmd=grep -q 'add notes' stand-in/task.txt", resultFormatJSONFlag,
	}
	out, stderr, err := f.ExecCommandCapture(ctx, args)
	framework.ExpectNoError(err, stderr)
	var result compare.MatrixResult
	framework.ExpectNoError(json.Unmarshal([]byte(out), &result))
	gomega.Expect(result.Passed).To(gomega.BeTrue())
	gomega.Expect(result.Tree).To(gomega.Equal(tree))
	gomega.Expect(result.Targets).To(gomega.HaveLen(2))
	for i, name := range []string{comparisonDocker, alternateName} {
		gomega.Expect(result.Targets[i].Provider).To(gomega.Equal(name))
		gomega.Expect(result.Targets[i].Passed).To(gomega.BeTrue())
		gomega.Expect(result.Targets[i].Outcome).To(gomega.Equal(compare.MatrixOutcomePassed))
		gomega.Expect(result.Targets[i].CleanupFailed).To(gomega.BeFalse())
	}
	gomega.Expect(comparisonWorkspaceProviders(ctx, f)).To(gomega.Equal(before))
}

func checkSavedCandidate(ctx context.Context, f *framework.Framework) {
	before := comparisonWorkspaceProviders(ctx, f)
	tree := compared(ctx, f)[goodCandidate].Tree
	_, stderr, err := f.ExecCommandCapture(ctx, []string{
		agentCommand,
		compareCommand,
		"check",
		compareName,
		goodCandidate,
		"--provider",
		alternateName,
		"--test-cmd=false",
		"--require-tree=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	})
	gomega.Expect(err).To(gomega.HaveOccurred())
	gomega.Expect(stderr).To(gomega.ContainSubstring("no longer matches"))
	gomega.Expect(comparisonWorkspaceProviders(ctx, f)).To(gomega.Equal(before))
	for _, command := range []string{"exit 7", "grep -q 'add notes' stand-in/task.txt"} {
		out, _, err := f.ExecCommandCapture(ctx, []string{
			agentCommand, compareCommand, "check", compareName, goodCandidate,
			"--provider", alternateName, "--test-cmd=" + command, resultFormatJSONFlag,
			"--require-tree", tree,
		})
		var result struct {
			Passed   bool   `json:"passed"`
			Provider string `json:"provider"`
			Tree     string `json:"tree"`
		}
		framework.ExpectNoError(json.Unmarshal([]byte(out), &result))
		gomega.Expect(result.Passed).To(gomega.Equal(command != "exit 7"))
		gomega.Expect(err == nil).To(gomega.Equal(result.Passed))
		gomega.Expect(result.Provider).To(gomega.Equal(alternateName))
		gomega.Expect(result.Tree).NotTo(gomega.BeEmpty())
		gomega.Expect(comparisonWorkspaceProviders(ctx, f)).To(gomega.Equal(before))
	}
}

var _ = ginkgo.Describe("devsy agent compare", ginkgo.Label("ci"), ginkgo.Ordered, func() {
	ginkgo.It("should run stand-in agents in their own copies and keep one as a branch",
		func(ctx context.Context) {
			initialDir, err := os.Getwd()
			framework.ExpectNoError(err)
			script, err := os.ReadFile( //nolint:gosec // test data
				filepath.Join(initialDir, "tests", "ci", "testdata", standIn))
			framework.ExpectNoError(err)
			source, f := setupCI(initialDir)
			framework.ExpectNoError(
				f.DevsyProviderAdd(
					ctx,
					"--from-existing",
					comparisonDocker,
					"--name",
					alternateName,
				),
			)
			ginkgo.DeferCleanup(f.DevsyProviderDelete, alternateName)
			framework.ExpectNoError(f.DevsyProviderUse(ctx, comparisonDocker))
			framework.ExpectNoError(
				os.WriteFile(filepath.Join(source, standIn), script, 0o600))
			gitIn(ctx, source, "init", "--quiet", "--initial-branch=main")
			gitIn(ctx, source, "add", "-A")
			gitIn(ctx, source, "commit", "--quiet", "-m", "init")
			head := gitIn(ctx, source, "rev-parse", "HEAD")
			for _, name := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
				ginkgo.GinkgoT().Setenv(name, "e2e")
			}
			for _, name := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
				ginkgo.GinkgoT().Setenv(name, "e2e@example.com")
			}
			ginkgo.DeferCleanup(func(ctx context.Context) {
				_, _, _ = f.ExecCommandCapture(ctx, []string{
					agentCommand, compareCommand, deleteSub, compareName, "--force",
				})
			})

			_, _, err = f.ExecCommandCapture(ctx, []string{
				agentCommand, compareCommand, runSub, compareName,
				"--source", source,
				"--task", "add notes",
				agentFlag, `good=sh stand-in-agent.sh "$DEVSY_TASK"`,
				agentFlag, `broken=STANDIN_MODE=fail sh stand-in-agent.sh "$DEVSY_TASK"`,
				agentFlag, `asks=STANDIN_MODE=wait sh stand-in-agent.sh "$DEVSY_TASK"`,
				dockerPlacement, "--keep-workspaces",
				placementFlag, "asks=" + alternateName,
				placementFlag, "broken=docker",
				"--waiting-exit", "3",
				"--test-cmd", "grep -q 'add notes' stand-in/task.txt",
			})
			gomega.Expect(err).To(gomega.HaveOccurred())

			candidates := compared(ctx, f)
			placements := comparisonWorkspaceProviders(ctx, f)
			for id, expected := range map[string]string{
				goodCandidate: comparisonDocker, brokenCandidate: comparisonDocker, "asks": alternateName,
			} {
				candidate := candidates[id]
				gomega.Expect(candidate.Provider).To(gomega.Equal(expected))
				gomega.Expect(placements).To(gomega.HaveKeyWithValue(candidate.Workspace, expected))
			}
			gomega.Expect(candidates[goodCandidate].State).To(gomega.Equal("changed"))
			gomega.Expect(candidates[goodCandidate].Tests).To(gomega.Equal("passed"))
			gomega.Expect(candidates[brokenCandidate].State).To(gomega.Equal("failed"))
			gomega.Expect(candidates[brokenCandidate].Files).To(gomega.BeNumerically(">", 0))
			gomega.Expect(candidates["asks"].State).To(gomega.Equal("waiting"))
			gomega.Expect(candidates["asks"].WorkspaceKept).To(gomega.BeTrue())

			patch := filepath.Join(ginkgo.GinkgoT().TempDir(), "candidate.patch")
			out, _, err := f.ExecCommandCapture(ctx, []string{
				agentCommand, compareCommand, "export", compareName, goodCandidate,
				"--output", patch, resultFormatJSONFlag,
			})
			framework.ExpectNoError(err)
			gomega.Expect(out).To(gomega.ContainSubstring(head))
			gitIn(ctx, source, "apply", "--check", patch)
			gomega.Expect(gitIn(ctx, source, "status", "--porcelain")).To(gomega.BeEmpty())

			_, _, err = f.ExecCommandCapture(ctx, []string{
				agentCommand,
				compareCommand,
				"answer",
				compareName,
				"asks",
				"the first one",
				dockerPlacement,
			})
			framework.ExpectNoError(err)
			gomega.Expect(compared(ctx, f)["asks"].State).To(gomega.Equal("changed"))

			const treeFlag = "--require-tree="
			guard := treeFlag + candidates[goodCandidate].Tree
			for _, rejected := range []string{treeFlag, treeFlag + gitIn(ctx, source, "rev-parse", "HEAD^{tree}")} {
				_, _, err = f.ExecCommandCapture(ctx, []string{
					agentCommand, compareCommand, "keep", compareName, goodCandidate, rejected,
				})
				gomega.Expect(err).To(gomega.HaveOccurred())
			}
			diff, _, err := f.ExecCommandCapture(ctx, []string{
				agentCommand,
				compareCommand,
				"diff",
				compareName,
				goodCandidate,
				guard,
				resultFormatPlainFlag,
			})
			framework.ExpectNoError(err)
			gomega.Expect(diff).To(gomega.ContainSubstring("+add notes"))

			checkSavedCandidate(ctx, f)
			checkMatrix(ctx, f, candidates[goodCandidate].Tree)

			_, _, err = f.ExecCommandCapture(ctx, []string{
				agentCommand, compareCommand, "keep", compareName, goodCandidate, guard,
			})
			framework.ExpectNoError(err)
			branch := "compare/" + compareName + "-good"
			gomega.Expect(gitIn(ctx, source, "show", branch+":stand-in/task.txt")).
				To(gomega.Equal("add notes"))
			gomega.Expect(gitIn(ctx, source, "rev-parse", "HEAD")).To(gomega.Equal(head))
			gomega.Expect(gitIn(ctx, source, "status", "--porcelain")).To(gomega.BeEmpty())

			_, _, err = f.ExecCommandCapture(ctx, []string{
				agentCommand, compareCommand, deleteSub, compareName, dockerPlacement,
			})
			framework.ExpectNoError(err)
			remaining := comparisonWorkspaceProviders(ctx, f)
			for _, candidate := range candidates {
				gomega.Expect(remaining).NotTo(gomega.HaveKey(candidate.Workspace))
			}
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))
})
