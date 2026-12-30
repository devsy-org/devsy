package mcp

import (
	"context"
	"encoding/json"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/gomega"
)

type setupExpectation struct {
	name   string
	runID  any
	passed bool
}

func checkMCPSetup(ctx context.Context, client *framework.MCPClient, expected setupExpectation) {
	workspace, runID, want := expected.name, expected.runID, expected.passed
	status, failed, err := client.CallTool(ctx, "workspace_setup_status", map[string]any{
		argName: workspace, "run_id": runID, "timeout_seconds": 30,
	})
	framework.ExpectNoError(err)
	gomega.Expect(failed).To(gomega.BeFalse())
	gomega.Expect(status["run_id"]).To(gomega.Equal(runID))
	gomega.Expect(status["passed"]).To(gomega.Equal(want))
	data, err := json.Marshal(status)
	framework.ExpectNoError(err)
	gomega.Expect(string(data)).NotTo(gomega.ContainSubstring("agent-hook-marker"))
	args := map[string]any{
		argWorkspace: workspace, argName: "after-setup", argTask: "test setup",
		"agent": "probe=echo started", "require_setup": runID, "setup_timeout_seconds": 10,
	}
	_, failed, err = client.CallTool(ctx, "agent_start", args)
	framework.ExpectNoError(err)
	gomega.Expect(failed).To(gomega.Equal(!want))
}
