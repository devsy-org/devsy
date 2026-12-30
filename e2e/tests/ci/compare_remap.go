package ci

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/compare"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const remapFrom = "old-provider"

var _ = ginkgo.Describe("devsy agent compare remap-provider", ginkgo.Label("ci"), func() {
	ginkgo.It("updates matching placements and preserves saved changes", func(ctx context.Context) {
		home, store := remapComparisonFixture()
		workspaceFile := writeRemapWorkspace(home, "cmp-mapped", alternateName)
		before, err := store.Load(compareName)
		framework.ExpectNoError(err)

		_, err = runComparisonRemap(ctx)
		framework.ExpectNoError(err)

		before.Options.Provider = alternateName
		before.Candidates[0].Provider = alternateName
		after, err := store.Load(compareName)
		framework.ExpectNoError(err)
		gomega.Expect(after).To(gomega.Equal(before))
		gomega.Expect(after.ProviderFor(after.Candidates[1])).To(gomega.Equal(alternateName))
		gomega.Expect(workspaceFile).To(gomega.BeAnExistingFile())
		workspaces := comparisonPlanContext(home, "workspaces")
		gomega.Expect(filepath.Join(workspaces, "cmp-legacy")).NotTo(gomega.BeAnExistingFile())
		gomega.Expect(filepath.Join(workspaces, "cmp-other")).NotTo(gomega.BeAnExistingFile())
	})

	ginkgo.DescribeTable("leaves the comparison unchanged when a workspace disagrees",
		func(ctx context.Context, name string) {
			home, store := remapComparisonFixture()
			writeRemapWorkspace(home, "cmp-legacy", name)
			before, err := store.Load(compareName)
			framework.ExpectNoError(err)

			stderr, err := runComparisonRemap(ctx)
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(stderr).
				To(gomega.ContainSubstring(fmt.Sprintf("records provider %q", name)))
			after, err := store.Load(compareName)
			framework.ExpectNoError(err)
			gomega.Expect(after).To(gomega.Equal(before))
		},
		ginkgo.Entry("the workspace still names the old provider", remapFrom),
		ginkgo.Entry("the workspace names a third provider", "other-provider"),
		ginkgo.Entry("the workspace has no provider name", ""),
	)

	ginkgo.It("refuses a comparison locked by another process", func(ctx context.Context) {
		home, store := remapComparisonFixture()
		unlock, err := store.Lock(compareName)
		framework.ExpectNoError(err)
		defer unlock()
		before, err := store.Load(compareName)
		framework.ExpectNoError(err)

		stderr, err := runComparisonRemap(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(stderr).To(gomega.ContainSubstring("comparison is in use by another process"))
		after, err := store.Load(compareName)
		framework.ExpectNoError(err)
		gomega.Expect(after).To(gomega.Equal(before))
		gomega.Expect(comparisonPlanContext(home, "workspaces")).NotTo(gomega.BeADirectory())
	})
})

func remapComparisonFixture() (string, compare.Store) {
	home := comparisonPlanHome()
	installPlanProvider(home, alternateName)
	cfg := fmt.Sprintf(
		"contexts:\n  default:\n    providers:\n      %s:\n        initialized: true\n",
		alternateName,
	)
	framework.ExpectNoError(os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfg), 0o600))
	store := compare.Store{Root: comparisonPlanContext(home, "comparisons")}
	framework.ExpectNoError(store.Save(&compare.Comparison{
		Name: compareName,
		PID:  12345,
		Options: compare.Options{
			Provider: remapFrom, Secrets: []string{"DEVSY_REMAP_ABSENT_SECRET"},
		},
		Candidates: []*compare.Candidate{
			{
				ID:        "mapped",
				Provider:  remapFrom,
				Workspace: "cmp-mapped",
				State:     compare.StateChanged,
				Tree:      "saved-tree",
			},
			{ID: "legacy", Workspace: "cmp-legacy", State: compare.StatePending},
			{
				ID:        "other",
				Provider:  "other-provider",
				Workspace: "cmp-other",
				State:     compare.StateFailed,
			},
		},
	}))
	return home, store
}

func writeRemapWorkspace(home, id, providerName string) string {
	dir := filepath.Join(comparisonPlanContext(home, "workspaces"), id)
	framework.ExpectNoError(os.MkdirAll(dir, 0o700))
	file := filepath.Join(dir, provider.WorkspaceConfigFile)
	data := fmt.Sprintf(`{"id":%q,"provider":{"name":%q}}`, id, providerName)
	framework.ExpectNoError(os.WriteFile(file, []byte(data), 0o600))
	return file
}

func runComparisonRemap(ctx context.Context) (string, error) {
	f := framework.NewDefaultFramework("bin")
	_, stderr, err := f.ExecCommandCapture(ctx, []string{
		agentCommand, compareCommand, "remap-provider", compareName,
		"--from", remapFrom, "--to", alternateName, planContextFlag, planPlainLogFlag,
	})
	return stderr, err
}
