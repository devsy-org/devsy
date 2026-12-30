package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	comparecmd "github.com/devsy-org/devsy/cmd/compare"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/compare"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const largeDiff = "large"

var _ = ginkgo.Describe("MCP comparison diffs", ginkgo.Label("mcp"), func() {
	ginkgo.It(
		"rejects empty candidate providers before creating a comparison",
		func(ctx context.Context) {
			home := ginkgo.GinkgoT().TempDir()
			ginkgo.GinkgoT().Setenv("DEVSY_HOME", home)
			client, err := framework.NewDefaultFramework("bin").StartMCPServer(ctx)
			framework.ExpectNoError(err)
			defer func() { _ = client.Close() }()
			_, failed, err := client.CallTool(ctx, "compare_start", map[string]any{
				argName:               "placement",
				"source":              home,
				"task":                "test",
				"agents":              []string{"one=true"},
				"candidate_providers": map[string]string{"one": ""},
			})
			framework.ExpectNoError(err)
			gomega.Expect(failed).To(gomega.BeTrue())
			store, err := comparecmd.OpenStore(&flags.GlobalFlags{})
			framework.ExpectNoError(err)
			gomega.Expect(filepath.Join(store.Root, "placement")).NotTo(gomega.BeADirectory())
		},
		ginkgo.SpecTimeout(framework.TimeoutShort()),
	)

	ginkgo.It("tells a caller when only part of a change is visible", func(ctx context.Context) {
		ginkgo.GinkgoT().Setenv("DEVSY_HOME", ginkgo.GinkgoT().TempDir())
		saveComparison(ctx)
		client, err := framework.NewDefaultFramework("bin").StartMCPServer(ctx)
		framework.ExpectNoError(err)
		defer func() { _ = client.Close() }()
		for _, id := range []string{"small", largeDiff} {
			out, failed, err := client.CallTool(ctx, "compare_diff", map[string]any{
				argName: "review", "candidate": id,
			})
			framework.ExpectNoError(err)
			gomega.Expect(failed).To(gomega.BeFalse())
			gomega.Expect(out).To(gomega.HaveKeyWithValue("truncated", id == largeDiff))
			gomega.Expect(out["diff"]).To(gomega.ContainSubstring("+first line"))
			if id == largeDiff {
				gomega.Expect(out["diff"]).To(gomega.HaveSuffix("... diff cut at 200 KiB"))
				gomega.Expect(out).NotTo(gomega.HaveKey("tree"))
			} else {
				gomega.Expect(out["tree"]).To(gomega.MatchRegexp(`^[0-9a-f]{40,64}$`))
				gomega.Expect(out["diff"]).To(gomega.ContainSubstring("Subproject commit "))
			}
		}
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))
})

func saveComparison(ctx context.Context) {
	store, err := comparecmd.OpenStore(&flags.GlobalFlags{})
	framework.ExpectNoError(err)
	dir := filepath.Join(store.Root, "review", "source.git")
	framework.ExpectNoError(os.MkdirAll(dir, 0o700))
	git := func(args ...string) string {
		out, err := batch.GitOutput(ctx, batch.GitCall{Dir: dir}, args...)
		framework.ExpectNoError(err)
		return strings.TrimSpace(out)
	}
	git("init", "-q")
	comparison := &compare.Comparison{Name: "review", Base: git("write-tree")}
	git("config", "diff.ignoreSubmodules", "all")
	id := git("-c", "user.name=Test", "-c", "user.email=test@example.com",
		"commit-tree", comparison.Base, "-m", "module")
	git("update-index", "--add", "--cacheinfo", "160000,"+id+",module")
	for _, id := range []string{"small", largeDiff} {
		text := "first line\n"
		if id == largeDiff {
			text += strings.Repeat("more lines\n", 21000)
		}
		framework.ExpectNoError(os.WriteFile(filepath.Join(dir, "change"), []byte(text), 0o600))
		git("add", "change")
		comparison.Candidates = append(comparison.Candidates, &compare.Candidate{
			ID: id, Tree: git("write-tree"), State: compare.StateChanged, Files: 1,
		})
	}
	framework.ExpectNoError(store.Save(comparison))
}
