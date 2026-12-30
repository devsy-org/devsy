package ci

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	compareDryRunFlag = "--dry-run"
	planResultFlag    = "--result-format=json"
	planContextFlag   = "--context=default"
	planPlainLogFlag  = "--log-format=plain"
)

type comparisonPlanResult struct {
	Name       string              `json:"name"`
	Source     string              `json:"source"`
	Tries      int                 `json:"tries"`
	HasTests   bool                `json:"hasTests"`
	Parallel   int                 `json:"parallel"`
	Candidates []comparisonPlanTry `json:"candidates"`
}

type comparisonPlanTry struct {
	ID        string `json:"id"`
	Agent     string `json:"agent"`
	Provider  string `json:"provider"`
	Workspace string `json:"workspace"`
	Try       int    `json:"try"`
}

var _ = ginkgo.Describe("devsy agent compare dry run", ginkgo.Label("ci"), func() {
	ginkgo.It("shows candidate placement without revealing inputs or creating run state",
		func(ctx context.Context) {
			home := comparisonPlanHome()
			installPlanProvider(home, alternateName)
			installPlanProvider(home, "docker")
			source := gitIn(ctx, ".", "rev-parse", "--show-toplevel")
			f := framework.NewDefaultFramework("bin")
			stdout, stderr, err := f.ExecCommandCapture(ctx, comparisonPlanArgs(
				planResultFlag, "--parallel=1", dockerPlacement,
				placementFlag, "try-2="+alternateName,
				"--setup-cmd=echo omit-setup", "--test-cmd=echo omit-test",
				"--provider-option=PLAN_TEST=omit-option", "--secret=DEVSY_PLAN_ABSENT_SECRET",
				"--pass-env=DEVSY_PLAN_TEST_VALUE",
			))
			framework.ExpectNoError(err)
			gomega.Expect(stderr).To(gomega.BeEmpty())
			gomega.Expect(stdout).NotTo(gomega.ContainSubstring("omit-"))
			var plan comparisonPlanResult
			framework.ExpectNoError(json.Unmarshal([]byte(stdout), &plan))
			gomega.Expect(plan.Name).To(gomega.Equal(compareName))
			gomega.Expect(plan.Source).To(gomega.Equal(source))
			gomega.Expect(plan.Tries).To(gomega.Equal(2))
			gomega.Expect(plan.HasTests).To(gomega.BeTrue())
			gomega.Expect(plan.Parallel).To(gomega.Equal(1))
			gomega.Expect(plan.Candidates).To(gomega.HaveLen(2))
			expectPlanTry(plan.Candidates[0], "try-1", "docker", 1)
			expectPlanTry(plan.Candidates[1], "try-2", alternateName, 2)
			gomega.Expect(plan.Candidates[1].Workspace).
				NotTo(gomega.Equal(plan.Candidates[0].Workspace))
			gomega.Expect(comparisonPlanContext(home, "comparisons")).NotTo(gomega.BeADirectory())
			gomega.Expect(comparisonPlanContext(home, "workspaces")).NotTo(gomega.BeADirectory())
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

	ginkgo.It(
		"rejects a missing default provider before recording a run",
		func(ctx context.Context) {
			home := comparisonPlanHome()
			f := framework.NewDefaultFramework("bin")
			_, stderr, err := f.ExecCommandCapture(ctx, comparisonPlanArgs("--provider=absent"))
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(stderr).To(gomega.ContainSubstring(`provider "absent" is not installed`))
			gomega.Expect(comparisonPlanContext(home, "comparisons")).NotTo(gomega.BeADirectory())
			gomega.Expect(comparisonPlanContext(home, "workspaces")).NotTo(gomega.BeADirectory())
		},
	)

	ginkgo.It("rejects an invalid mapping before recording a run", func(ctx context.Context) {
		home := comparisonPlanHome()
		f := framework.NewDefaultFramework("bin")
		_, stderr, err := f.ExecCommandCapture(ctx, comparisonPlanArgs(
			resultFormatPlainFlag, placementFlag, "try=remote",
		))
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(stderr).To(gomega.ContainSubstring(`no candidate "try"`))
		gomega.Expect(comparisonPlanContext(home, "comparisons")).NotTo(gomega.BeADirectory())
		gomega.Expect(comparisonPlanContext(home, "workspaces")).NotTo(gomega.BeADirectory())
	})

	ginkgo.It(
		"rejects an existing run without resuming it or creating a lock",
		func(ctx context.Context) {
			home := comparisonPlanHome()
			root := comparisonPlanContext(home, "comparisons")
			saved := filepath.Join(root, compareName, "compare.json")
			state := `{"name":"e2e-compare","options":{"parallel":3},"candidates":[]}`
			framework.ExpectNoError(os.MkdirAll(filepath.Dir(saved), 0o700))
			framework.ExpectNoError(os.WriteFile(saved, []byte(state), 0o600))
			f := framework.NewDefaultFramework("bin")
			_, stderr, err := f.ExecCommandCapture(ctx, []string{
				agentCommand, compareCommand, runSub, compareName, compareDryRunFlag,
				planContextFlag, planPlainLogFlag, "--retry-failed",
			})
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(stderr).
				To(gomega.ContainSubstring("already exists: --dry-run requires a new name"))
			dir, err := os.OpenRoot(root)
			framework.ExpectNoError(err)
			ginkgo.DeferCleanup(dir.Close)
			contents, err := dir.ReadFile(filepath.Join(compareName, "compare.json"))
			framework.ExpectNoError(err)
			gomega.Expect(string(contents)).To(gomega.Equal(state))
			gomega.Expect(filepath.Join(root, compareName+".lock")).NotTo(gomega.BeAnExistingFile())
			gomega.Expect(comparisonPlanContext(home, "workspaces")).NotTo(gomega.BeADirectory())
		},
	)
})

func comparisonPlanArgs(extra ...string) []string {
	return append([]string{
		agentCommand, compareCommand, runSub, compareName, compareDryRunFlag,
		planContextFlag, planPlainLogFlag, "--task=omit-task",
		agentFlag, "try=echo omit-agent", "--tries=2",
	}, extra...)
}

func comparisonPlanHome() string {
	t := ginkgo.GinkgoT()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(config.EnvHome, home)
	t.Setenv(config.EnvConfig, filepath.Join(home, "config.yaml"))
	t.Setenv(config.EnvDisableTelemetry, config.BoolTrue)
	t.Setenv("DEVSY_PLAN_TEST_VALUE", "omit-env")
	return home
}

func installPlanProvider(home, name string) {
	dir := filepath.Join(comparisonPlanContext(home, "providers"), name)
	framework.ExpectNoError(os.MkdirAll(dir, 0o700))
	manifest := `{"name":"` + name + `","exec":{"command":["true"]}}`
	framework.ExpectNoError(os.WriteFile(
		filepath.Join(dir, provider.ProviderConfigFile), []byte(manifest), 0o600,
	))
}

func comparisonPlanContext(home, child string) string {
	return filepath.Join(home, "contexts", "default", child)
}

func expectPlanTry(candidate comparisonPlanTry, id, providerName string, try int) {
	gomega.Expect(candidate.ID).To(gomega.Equal(id))
	gomega.Expect(candidate.Agent).To(gomega.Equal("try"))
	gomega.Expect(candidate.Try).To(gomega.Equal(try))
	gomega.Expect(candidate.Provider).To(gomega.Equal(providerName))
	gomega.Expect(candidate.Workspace).To(gomega.HavePrefix("cmp-" + compareName + "-" + id + "-"))
}
