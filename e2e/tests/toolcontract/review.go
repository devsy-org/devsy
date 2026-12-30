package toolcontract

import (
	"context"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/gomega"
)

const standInTask = "stand-in"

func (t *tool) checkReviewedDiscard(ctx context.Context) {
	const ref = "refs/devsy/agent-tasks/" + standInTask + "/discarded"
	ssh := func(command string) string {
		return t.succeed(ctx, "workspace", "ssh", t.workspace, "--command", command)
	}
	guard := t.reviewGuard(ctx)
	ssh("echo edited > result.txt")
	stale := t.run(ctx, "agent", "discard", t.workspace, standInTask, guard)
	gomega.Expect(stale.exit).To(gomega.Equal(t.contract.ExitCodes["failure"]))
	gomega.Expect(stale.stderr).To(gomega.ContainSubstring("changed after review"))
	gomega.Expect(ssh("! git show-ref --verify --quiet " + ref + " && cat result.txt")).
		To(gomega.Equal("edited\n"))

	current := t.reviewGuard(ctx)
	views := decode[[]map[string]any](
		t.succeed(ctx, "agent", "discard", t.workspace, standInTask, current),
	)
	gomega.Expect(views).To(gomega.HaveLen(1))
	t.expectOutput("agentTask", views[0])
	gomega.Expect(views[0]["discarded"]).To(gomega.BeTrue())
	gomega.Expect(ssh("test ! -e result.txt && git show " + ref + ":result.txt")).
		To(gomega.Equal("edited\n"))
}

func (t *tool) reviewGuard(ctx context.Context) string {
	result := decode[map[string]any](t.succeed(ctx, "agent", "review", t.workspace, standInTask))
	t.expectOutput("agentReview", result)
	id, ok := result["id"].(string)
	gomega.Expect(ok).To(gomega.BeTrue())
	gomega.Expect(id).NotTo(gomega.BeEmpty())
	return "--review-id=" + id
}

func (t *tool) checkReviewedKeep(ctx context.Context) {
	client, err := framework.NewDefaultFramework(filepath.Dir(t.binary)).StartMCPServer(ctx)
	framework.ExpectNoError(err)
	defer func() { _ = client.Close() }()
	const (
		workspaceField = "workspace"
		reviewField    = "review_id"
		nameField      = "name"
		diffField      = "diff"
	)
	review := func() map[string]any {
		out, failed, err := client.CallTool(ctx, "agent_review", map[string]any{
			workspaceField: t.workspace, nameField: standInTask, "for_keep": true,
		})
		framework.ExpectNoError(err)
		gomega.Expect(failed).To(gomega.BeFalse())
		gomega.Expect(out["truncated"]).To(gomega.BeFalse())
		gomega.Expect(out[reviewField]).NotTo(gomega.BeEmpty())
		return out
	}
	keep := func(result map[string]any) bool {
		_, failed, err := client.CallTool(ctx, "agent_keep", map[string]any{
			workspaceField: t.workspace, nameField: standInTask, reviewField: result[reviewField],
		})
		framework.ExpectNoError(err)
		return !failed
	}
	guard := t.reviewGuard(ctx)
	before := review()
	gomega.Expect(before[diffField]).To(gomega.ContainSubstring("+done"))
	t.succeed(ctx, workspaceField, "ssh", t.workspace, "--command", "echo edited > result.txt")
	gomega.Expect(keep(before)).To(gomega.BeFalse())
	stale := t.run(ctx, "agent", "keep", t.workspace, standInTask, guard)
	gomega.Expect(stale.exit).NotTo(gomega.BeZero())
	gomega.Expect(t.agentTask(ctx, standInTask)).NotTo(gomega.HaveKeyWithValue("kept", true))
	current := t.reviewGuard(ctx)
	after := review()
	gomega.Expect(after[diffField]).To(gomega.ContainSubstring("+edited"))
	gomega.Expect(keep(after)).To(gomega.BeTrue())
	gomega.Expect(t.agentTask(ctx, standInTask)["kept"]).To(gomega.BeTrue())
	t.succeed(ctx, "agent", "keep", t.workspace, standInTask, current)
	gomega.Expect(t.agentTask(ctx, standInTask)["kept"]).To(gomega.BeTrue())
}
