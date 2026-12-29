package mcp

import (
	"context"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("MCP retained setup history", ginkgo.Label("mcp"), func() {
	ginkgo.It("pages through removed workspaces in the current context", func(ctx context.Context) {
		t := ginkgo.GinkgoT()
		t.Setenv(config.EnvHome, t.TempDir())
		t.Setenv(config.EnvConfig, "")
		t.Setenv("DEVSY_CONTEXT", "default")
		config.ResetPathManager()
		ginkgo.DeferCleanup(config.ResetPathManager)
		store, err := workspacelogs.OpenDefault()
		framework.ExpectNoError(err)
		for _, scope := range []string{"default", "other", "default"} {
			_, err := store.CreateRun(workspacelogs.RunSpec{
				Context:            scope,
				Command:            "up",
				WorkspaceIDAtStart: scope + "-gone",
				TaskID:             "background",
			})
			framework.ExpectNoError(err)
		}
		client, err := framework.NewDefaultFramework("bin").StartMCPServer(ctx)
		framework.ExpectNoError(err)
		defer func() { _ = client.Close() }()
		args := map[string]any{"limit": 1}
		var ids []any
		for page := range 2 {
			out, failed, err := client.CallTool(ctx, "workspace_setup_runs", args)
			framework.ExpectNoError(err)
			gomega.Expect(failed).To(gomega.BeFalse(), "%v", out)
			gomega.Expect(out["has_more"]).To(gomega.Equal(page == 0))
			runs, ok := out["runs"].([]any)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(runs).To(gomega.HaveLen(1))
			run, ok := runs[0].(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(run["workspace_at_start"]).To(gomega.Equal("default-gone"))
			gomega.Expect(run["operation_id"]).To(gomega.Equal("background"))
			gomega.Expect(run["run_id"]).NotTo(gomega.BeEmpty())
			ids = append(ids, run["run_id"])
			args["after"] = out["next_cursor"]
		}
		gomega.Expect(ids[0]).NotTo(gomega.Equal(ids[1]))
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))
})
