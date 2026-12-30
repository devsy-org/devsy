package toolcontract

import (
	"context"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/gomega"
)

func (t *tool) checkReviewedKeep(ctx context.Context) {
	client, err := framework.NewDefaultFramework(filepath.Dir(t.binary)).StartMCPServer(ctx)
	framework.ExpectNoError(err)
	defer func() { _ = client.Close() }()
	const (
		workspaceField = "workspace"
		taskName       = "stand-in"
		reviewField    = "review_id"
		nameField      = "name"
		diffField      = "diff"
	)
	review := func() map[string]any {
		out, failed, err := client.CallTool(ctx, "agent_review", map[string]any{
			workspaceField: t.workspace, nameField: taskName, "for_keep": true,
		})
		framework.ExpectNoError(err)
		gomega.Expect(failed).To(gomega.BeFalse())
		gomega.Expect(out["truncated"]).To(gomega.BeFalse())
		gomega.Expect(out[reviewField]).NotTo(gomega.BeEmpty())
		return out
	}
	keep := func(result map[string]any) bool {
		_, failed, err := client.CallTool(ctx, "agent_keep", map[string]any{
			workspaceField: t.workspace, nameField: taskName, reviewField: result[reviewField],
		})
		framework.ExpectNoError(err)
		return !failed
	}
	cliReview := func() string {
		result := decode[map[string]any](t.succeed(ctx, "agent", "review", t.workspace, taskName))
		t.expectOutput("agentReview", result)
		id, ok := result["id"].(string)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(id).NotTo(gomega.BeEmpty())
		return "--review-id=" + id
	}
	guard := cliReview()
	before := review()
	gomega.Expect(before[diffField]).To(gomega.ContainSubstring("+done"))
	t.succeed(ctx, workspaceField, "ssh", t.workspace, "--command", "echo edited > result.txt")
	gomega.Expect(keep(before)).To(gomega.BeFalse())
	stale := t.run(ctx, "agent", "keep", t.workspace, taskName, guard)
	gomega.Expect(stale.exit).NotTo(gomega.BeZero())
	gomega.Expect(t.agentTask(ctx, taskName)).NotTo(gomega.HaveKeyWithValue("kept", true))
	current := cliReview()
	after := review()
	gomega.Expect(after[diffField]).To(gomega.ContainSubstring("+edited"))
	gomega.Expect(keep(after)).To(gomega.BeTrue())
	t.succeed(ctx, "agent", "keep", t.workspace, taskName, current)
	gomega.Expect(t.agentTask(ctx, taskName)["kept"]).To(gomega.BeTrue())
}
