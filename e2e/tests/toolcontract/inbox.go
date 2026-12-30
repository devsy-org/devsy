package toolcontract

import (
	"context"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/gomega"
)

func (t *tool) checkInbox(ctx context.Context) {
	const command = "inbox"
	out := decode[map[string]any](t.succeed(ctx, command, t.workspace, "--group=review"))
	t.expectOutput("agentInbox", out)
	gomega.Expect(out["unreachable"]).To(gomega.BeEmpty())
	items := out["items"].([]any)
	gomega.Expect(items).To(gomega.HaveLen(1))
	item := items[0].(map[string]any)
	t.expectOutput("inboxItem", item)
	gomega.Expect(item["name"]).To(gomega.Equal(standInTask))
	gomega.Expect(item["group"]).To(gomega.Equal("review"))
	gomega.Expect(item["workspace"]).To(gomega.Equal(t.workspace))
	gomega.Expect(t.run(ctx, command, "--group=invalid").exit).NotTo(gomega.BeZero())
	client, err := framework.NewDefaultFramework(filepath.Dir(t.binary)).StartMCPServer(ctx)
	framework.ExpectNoError(err)
	defer func() { _ = client.Close() }()
	got, failed, err := client.CallTool(ctx, "agent_inbox", map[string]any{
		"workspace": t.workspace, "group": "review",
	})
	framework.ExpectNoError(err)
	gomega.Expect(failed).To(gomega.BeFalse())
	gomega.Expect(got).To(gomega.Equal(out))
}

func (t *tool) expectEmptyInbox(ctx context.Context) {
	out := t.succeed(ctx, "inbox", t.workspace)
	gomega.Expect(out).To(gomega.MatchJSON(`{"items":[],"unreachable":[]}`))
}
