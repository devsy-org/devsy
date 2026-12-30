package mcp

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	argTask      = "task"
	argName      = "name"
	argCommand   = "command"
	argSource    = "source"
	argWorkspace = "workspace"
)

func checkAgentLogTail(ctx context.Context, client *framework.MCPClient, workspace string) {
	const taskName = "tail-check"
	_, failed, err := client.CallTool(ctx, "agent_start", map[string]any{
		argWorkspace: workspace, argName: taskName, argTask: "produce output",
		"agent": "standin=printf first-last",
	})
	framework.ExpectNoError(err)
	gomega.Expect(failed).To(gomega.BeFalse())
	args := map[string]any{argWorkspace: workspace, argName: taskName, "max_bytes": 4}
	gomega.Eventually(ctx, func(g gomega.Gomega) {
		result, failed, err := client.CallTool(ctx, "agent_logs", args)
		g.Expect(err).NotTo(gomega.HaveOccurred())
		g.Expect(failed).To(gomega.BeFalse())
		g.Expect(result["status"]).To(gomega.Equal("done"))
		g.Expect(result["logs"]).To(gomega.Equal("last"))
		g.Expect(result["truncated"]).To(gomega.BeTrue())
	}).WithPolling(time.Second).WithTimeout(framework.TimeoutShort()).Should(gomega.Succeed())
}

var _ = ginkgo.Describe("devsy mcp serve", ginkgo.Label("mcp"), ginkgo.Ordered, func() {
	var initialDir string

	ginkgo.BeforeEach(func() {
		var err error
		initialDir, err = os.Getwd()
		framework.ExpectNoError(err)
	})

	ginkgo.It("lists a running workspace via workspace_list and execs a command via workspace_exec",
		func(ctx context.Context) {
			tempDir, f, err := framework.SetupDockerWorkspaceAndUp(
				ctx,
				"tests/mcp/testdata/basic",
				initialDir,
			)
			framework.ExpectNoError(err)

			client, err := f.StartMCPServer(ctx)
			framework.ExpectNoError(err)
			defer func() { _ = client.Close() }()

			listResult, isErr, err := client.CallTool(ctx, "workspace_list", map[string]any{})
			framework.ExpectNoError(err)
			gomega.Expect(isErr).To(gomega.BeFalse())
			workspaces, ok := listResult["workspaces"].([]any)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(workspaces).NotTo(gomega.BeEmpty())

			execResult, isErr, err := client.CallTool(ctx, "workspace_exec", map[string]any{
				argName:    tempDir,
				argCommand: []string{"echo", "-n", "hello-from-mcp"},
			})
			framework.ExpectNoError(err)
			gomega.Expect(isErr).To(gomega.BeFalse())
			gomega.Expect(execResult["stdout"]).To(gomega.Equal("hello-from-mcp"))
			gomega.Expect(execResult["exit_code"]).To(gomega.BeNumerically("==", 0))
			checkAgentLogTail(ctx, client, filepath.Base(tempDir))
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("creates, stops, starts and deletes a workspace with its own tools",
		func(ctx context.Context) {
			tempDir, f, err := framework.SetupDockerWorkspace(
				"tests/mcp/testdata/basic",
				initialDir,
			)
			framework.ExpectNoError(err)

			client, err := f.StartMCPServer(ctx)
			framework.ExpectNoError(err)
			defer func() { _ = client.Close() }()

			call := func(tool string, args map[string]any) map[string]any {
				result, isErr, err := client.CallTool(ctx, tool, args)
				framework.ExpectNoError(err)
				gomega.Expect(isErr).To(gomega.BeFalse(), "%s failed: %v", tool, result)
				return result
			}
			name := filepath.Base(tempDir)
			state := func() any {
				return call("workspace_status", map[string]any{argName: name})["state"]
			}

			call("workspace_create", map[string]any{argSource: tempDir, argName: name})
			gomega.Expect(state()).To(gomega.Equal("Running"))
			written := call("workspace_exec", map[string]any{
				argName: name, argCommand: []string{"cat"}, "stdin": "it's $HOME\n",
			})
			gomega.Expect(written["stdout"]).To(gomega.Equal("it's $HOME\n"))
			call("workspace_stop", map[string]any{argName: name})
			gomega.Expect(state()).To(gomega.Equal("Stopped"))
			call("workspace_start", map[string]any{argName: name})
			gomega.Expect(state()).To(gomega.Equal("Running"))
			call("workspace_delete", map[string]any{argName: name})

			submitted := call("workspace_create", map[string]any{
				argSource: tempDir, argName: name, "background": true,
			})
			task := map[string]any{"operation_id": submitted["operation_id"]}
			gomega.Eventually(ctx, func() any {
				return call("operation_status", task)["done"]
			}).WithPolling(time.Second).WithTimeout(framework.TimeoutShort()).
				Should(gomega.BeTrue())
			status := call("operation_status", task)
			gomega.Expect(status["status"]).To(gomega.Equal("succeeded"))
			gomega.Expect(status["run_id"]).NotTo(gomega.BeEmpty())
			logs := call("workspace_setup_logs", map[string]any{
				argName: name, "run_id": status["run_id"],
			})
			gomega.Expect(logs["run_id"]).To(gomega.Equal(status["run_id"]))
			checkMCPSetup(ctx, client, setupExpectation{name, status["run_id"], true})
			gomega.Expect(state()).To(gomega.Equal("Running"))
			call("workspace_delete", map[string]any{argName: name})
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

	ginkgo.It("reports a lifecycle hook that failed after create succeeded",
		func(ctx context.Context) {
			tempDir, f, err := framework.SetupDockerWorkspace(
				"tests/mcp/testdata/hook",
				initialDir,
			)
			framework.ExpectNoError(err)

			client, err := f.StartMCPServer(ctx)
			framework.ExpectNoError(err)
			defer func() { _ = client.Close() }()

			call := func(tool string, args map[string]any) map[string]any {
				result, isErr, err := client.CallTool(ctx, tool, args)
				framework.ExpectNoError(err)
				gomega.Expect(isErr).To(gomega.BeFalse(), "%s failed: %v", tool, result)
				return result
			}
			name := filepath.Base(tempDir)
			call("workspace_create", map[string]any{argSource: tempDir, argName: name})

			var logs map[string]any
			gomega.Eventually(ctx, func() any {
				logs = call("workspace_setup_logs", map[string]any{argName: name})
				return logs["done"]
			}).WithPolling(time.Second).WithTimeout(framework.TimeoutShort()).
				Should(gomega.BeTrue())
			gomega.Expect(logs["failed"]).To(gomega.BeTrue())
			checkMCPSetup(ctx, client, setupExpectation{name, logs["run_id"], false})
			gomega.Expect(logs["steps"]).To(gomega.ContainElement(gomega.And(
				gomega.HaveKeyWithValue("step", "postCreateCommand"),
				gomega.HaveKeyWithValue("exit_code", gomega.BeNumerically("==", 4)),
				gomega.HaveKeyWithValue("output", gomega.ContainSubstring("agent-hook-marker")),
			)))
			call("workspace_delete", map[string]any{argName: name})
		}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

	ginkgo.It("returns an isError result for an unknown workspace name",
		func(ctx context.Context) {
			f := framework.NewDefaultFramework(initialDir + "/bin")
			client, err := f.StartMCPServer(ctx)
			framework.ExpectNoError(err)
			defer func() { _ = client.Close() }()

			_, isErr, err := client.CallTool(ctx, "workspace_exec", map[string]any{
				"name":     "definitely-not-a-real-workspace",
				argCommand: []string{"echo", "hi"},
			})
			framework.ExpectNoError(err)
			gomega.Expect(isErr).To(gomega.BeTrue())
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))
})
