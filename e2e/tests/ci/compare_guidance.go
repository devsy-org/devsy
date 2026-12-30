package ci

import (
	"context"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/compare"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("comparison review guidance", ginkgo.Label("ci"), func() {
	ginkgo.It("offers guarded review only for saved changed candidates", func(ctx context.Context) {
		home := comparisonPlanHome()
		store := compare.Store{Root: comparisonPlanContext(home, "comparisons")}
		f := framework.NewDefaultFramework("bin")
		const status = "status"
		args := []string{"agent", "compare", status, "--result-format=plain"}
		text, _, err := f.ExecCommandCapture(ctx, args)
		framework.ExpectNoError(err)
		gomega.Expect(text).To(gomega.ContainSubstring("devsy agent compare run --help"))
		tree := strings.Repeat("a", 40)
		framework.ExpectNoError(store.Save(&compare.Comparison{
			Name: "demo", Candidates: []*compare.Candidate{
				{ID: "saved", State: compare.StateChanged, Tree: tree},
				{ID: "unsaved", State: compare.StateChanged, Tree: tree, Unsaved: true},
			},
		}))
		text, _, err = f.ExecCommandCapture(ctx,
			[]string{"agent", "compare", status, "demo", "--result-format=plain"})
		framework.ExpectNoError(err)
		gomega.Expect(text).To(gomega.ContainSubstring(
			"devsy agent compare diff demo saved --require-tree " + tree))
		gomega.Expect(text).NotTo(gomega.ContainSubstring("diff demo unsaved"))
		gomega.Expect(text).NotTo(gomega.ContainSubstring("compare keep"))
	})
})
