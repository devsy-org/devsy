package ci

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	compareCommand = "compare"
	agentCommand   = "agent"
	agentFlag      = "--agent"
	compareName    = "e2e-compare"
	standIn        = "stand-in-agent.sh"
)

type comparedCandidate struct {
	ID            string `json:"id"`
	State         string `json:"state"`
	Tests         string `json:"tests"`
	Files         int    `json:"files"`
	WorkspaceKept bool   `json:"workspaceKept"`
}

func compared(ctx context.Context, f *framework.Framework) map[string]comparedCandidate {
	stdout, _, err := f.ExecCommandCapture(ctx, []string{
		agentCommand, compareCommand, "status", compareName, "--result-format=json",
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
				"--waiting-exit", "3",
				"--test-cmd", "grep -q 'add notes' stand-in/task.txt",
			})
			gomega.Expect(err).To(gomega.HaveOccurred())

			candidates := compared(ctx, f)
			gomega.Expect(candidates["good"].State).To(gomega.Equal("changed"))
			gomega.Expect(candidates["good"].Tests).To(gomega.Equal("passed"))
			gomega.Expect(candidates["broken"].State).To(gomega.Equal("failed"))
			gomega.Expect(candidates["broken"].Files).To(gomega.BeNumerically(">", 0))
			gomega.Expect(candidates["asks"].State).To(gomega.Equal("waiting"))
			gomega.Expect(candidates["asks"].WorkspaceKept).To(gomega.BeTrue())

			_, _, err = f.ExecCommandCapture(ctx, []string{
				agentCommand, compareCommand, "answer", compareName, "asks", "the first one",
			})
			framework.ExpectNoError(err)
			gomega.Expect(compared(ctx, f)["asks"].State).To(gomega.Equal("changed"))

			diff, _, err := f.ExecCommandCapture(ctx, []string{
				agentCommand, compareCommand, "diff", compareName, "good", resultFormatPlainFlag,
			})
			framework.ExpectNoError(err)
			gomega.Expect(diff).To(gomega.ContainSubstring("+add notes"))

			_, _, err = f.ExecCommandCapture(ctx, []string{
				agentCommand, compareCommand, "keep", compareName, "good",
			})
			framework.ExpectNoError(err)
			branch := "compare/" + compareName + "-good"
			gomega.Expect(gitIn(ctx, source, "show", branch+":stand-in/task.txt")).
				To(gomega.Equal("add notes"))
			gomega.Expect(gitIn(ctx, source, "rev-parse", "HEAD")).To(gomega.Equal(head))
			gomega.Expect(gitIn(ctx, source, "status", "--porcelain")).To(gomega.BeEmpty())

			_, _, err = f.ExecCommandCapture(ctx, []string{
				agentCommand, compareCommand, deleteSub, compareName,
			})
			framework.ExpectNoError(err)
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))
})
