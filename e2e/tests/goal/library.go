package goal

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/goal"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	runGoalCommand = "run"
	goalNameFlag   = "--name"
	goalFlag       = "--goal"
	goalAgentFlag  = "--agent"
	goalSourceFlag = "--source"
	goalStateFlag  = "--state"
)

var _ = ginkgo.Describe("test-only goals", ginkgo.Label("goal"), func() {
	ginkgo.DescribeTable(
		"rejects unusable check placement before starting work",
		func(ctx context.Context, extra []string) {
			t := ginkgo.GinkgoT()
			t.Setenv("DEVSY_HOME", t.TempDir())
			args := []string{
				agentCommand,
				runGoalCommand,
				goalNameFlag,
				"placement",
				goalFlag,
				"change version",
				goalAgentFlag,
				"writer=false",
				goalSourceFlag,
				t.TempDir(),
				goalStateFlag,
				t.TempDir(),
			}
			_, stderr, err := framework.NewDefaultFramework("bin").
				ExecCommandCapture(ctx, append(args, extra...))
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(stderr).To(gomega.MatchRegexp("check.provider"))
		},
		ginkgo.Entry(
			"host-only execution",
			[]string{"--on-this-machine", "--check-provider=docker"},
		),
		ginkgo.Entry("empty provider", []string{"--check-provider", ""}),
		ginkgo.Entry("invalid provider", []string{"--check-provider=../other"}),
	)

	ginkgo.It("checks a library change against the base and the result", func(ctx context.Context) {
		t := ginkgo.GinkgoT()
		t.Setenv("DEVSY_HOME", t.TempDir())
		p := project{dir: t.TempDir(), state: t.TempDir()}
		p.git(ctx, "init", "-q", "-b", "main")
		p.write(".devsy/delivery.json", `{"test":"sh test.sh"}`)
		p.write("test.sh", "test -s version\n")
		p.write("version", "old\n")
		p.git(ctx, "add", "-A")
		p.git(ctx, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "start")
		base := p.git(ctx, "rev-parse", "main")
		if runtime.GOOS == "linux" {
			onlyProjectTools()
		}
		f := framework.NewDefaultFramework("bin")
		stdout, stderr, err := f.ExecCommandCapture(ctx, []string{
			agentCommand,
			runGoalCommand,
			goalSourceFlag,
			p.dir,
			goalStateFlag,
			p.state,
			goalNameFlag,
			"library",
			goalFlag,
			"Set version to new",
			goalAgentFlag,
			"writer=echo new > version",
			"--on-this-machine",
			"--test-check",
			"version=grep -Fx new version",
			"--test-check",
			"value=test \"$(cat version)\" = new",
			jsonResultFlag,
		})
		framework.ExpectNoError(err, "%s %s", stdout, stderr)
		var record goal.Record
		framework.ExpectNoError(json.Unmarshal([]byte(stdout), &record))
		gomega.Expect(record.Outcome).To(gomega.Equal(goal.OutcomeDelivered), record.Reason)
		gomega.Expect(record.Deployment).To(gomega.BeNil())
		gomega.Expect(p.git(ctx, "rev-parse", "main")).To(gomega.Equal(base))
		gomega.Expect(p.git(ctx, "show", "goal/library:version")).To(gomega.Equal("new"))
		gomega.Expect(verify(ctx, f, record, 0).Matches).To(gomega.BeTrue())
		verifyOfflineBundle(ctx, f, p, record)
	}, ginkgo.SpecTimeout(framework.TimeoutModerate()))
})

func onlyProjectTools() {
	t := ginkgo.GinkgoT()
	dir := t.TempDir()
	for _, name := range []string{"git", "sh", "grep", "cat"} {
		path, err := exec.LookPath(name)
		framework.ExpectNoError(err)
		framework.ExpectNoError(os.Symlink(path, filepath.Join(dir, name)))
	}
	t.Setenv("PATH", dir)
	t.Setenv("DEVSY_BROWSER", "")
}
