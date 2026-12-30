package goal

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/goal"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("reusing goal evidence", ginkgo.Label("goal"), func() {
	ginkgo.It(
		"preserves changed evidence and refuses to reuse the result",
		func(ctx context.Context) {
			t := ginkgo.GinkgoT()
			t.Setenv("DEVSY_HOME", t.TempDir())
			p := project{dir: t.TempDir(), state: t.TempDir()}
			p.git(ctx, "init", "-q", "-b", "main")
			p.write(".devsy/delivery.json", `{"test":"test -f base"}`)
			p.write("base", "base\n")
			p.git(ctx, "add", "-A")
			p.git(ctx, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "start")
			spec := goal.Task{
				ID:        "reuse",
				Goal:      "Create output",
				Source:    p.dir,
				Agent:     "echo created > result",
				AgentName: writer,
				Deliver:   goal.DeliverBranch,
				Checks: []goal.Check{
					{Name: "output", Run: "test -s result", Stage: goal.StageTest},
				},
			}
			data, err := json.Marshal(spec)
			framework.ExpectNoError(err)
			file := filepath.Join(p.state, "input.json")
			framework.ExpectNoError(os.WriteFile(file, data, 0o600))
			const command = "agent"
			args := []string{
				command,
				runGoalCommand,
				"--file",
				file,
				goalStateFlag,
				p.state,
				"--result-format=json",
			}
			f := framework.NewDefaultFramework("bin")
			first, stderr, err := f.ExecCommandCapture(ctx, args)
			framework.ExpectNoError(err, "%s", stderr)
			var record goal.Record
			framework.ExpectNoError(json.Unmarshal([]byte(first), &record))
			gomega.Expect(record.Outcome).To(gomega.Equal(goal.OutcomeDelivered))
			path := filepath.Join(record.EvidenceDir, "attempt-1", "test.log")
			framework.ExpectNoError(os.WriteFile(path, []byte("edited"), 0o600))
			stdout, stderr, err := f.ExecCommandCapture(ctx, args)
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(stdout).To(gomega.BeEmpty())
			gomega.Expect(stderr).To(gomega.ContainSubstring(command + " verify"))
			verdict := verify(ctx, f, record, 2)
			gomega.Expect(verdict.Matches).To(gomega.BeFalse())
			gomega.Expect(p.git(ctx, "rev-parse", record.Branch)).To(gomega.Equal(record.Commit))
		},
		ginkgo.SpecTimeout(framework.TimeoutModerate()),
	)
})
