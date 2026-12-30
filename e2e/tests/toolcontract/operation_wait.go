package toolcontract

import (
	"context"
	"errors"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/task"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("waiting for a workspace operation", ginkgo.Label("tool-contract"), func() {
	ginkgo.It("can time out and wait again for the same run", func(ctx context.Context) {
		fixture := newOperationFixture()
		opts := task.CreateOptions{
			Command:     "up",
			WorkspaceID: operationWorkspace,
			RunID:       "run-success",
		}
		worker := fixture.create(opts)
		framework.ExpectNoError(worker.HoldWorkerLock())
		ginkgo.DeferCleanup(worker.ReleaseWorkerLock)
		got := fixture.run(
			ctx,
			workspaceCommand,
			operationCommand,
			waitVerb,
			worker.ID(),
			"--timeout=100ms",
		)
		gomega.Expect(got.exit).To(gomega.Equal(1), got.stderr)
		gomega.Expect(got.stdout).To(gomega.BeEmpty())
		gomega.Expect(lastObject(got.stderr)["code"]).To(gomega.Equal("deadline_exceeded"))

		const containerID = "retained-container"
		framework.ExpectNoError(worker.Succeed(&devcconfig.Result{
			ContainerDetails: &devcconfig.ContainerDetails{ID: containerID},
		}))
		for _, verb := range []string{waitVerb, statusVerb} {
			result := decode[map[string]any](
				fixture.succeed(ctx, workspaceCommand, operationCommand, verb, worker.ID()),
			)
			fixture.expectOutput("upResult", result)
			gomega.Expect(result["kind"]).To(gomega.Equal("result"))
			gomega.Expect(result["outcome"]).To(gomega.Equal("success"))
			gomega.Expect(result[operationRunID]).To(gomega.Equal(opts.RunID))
			gomega.Expect(result["containerId"]).To(gomega.Equal(containerID))
		}
		fixture.expectOnlyOperation(
			fixture.succeed(ctx, workspaceCommand, operationCommand, listVerb),
			task.State{
				ID: worker.ID(), WorkspaceID: opts.WorkspaceID, Command: opts.Command,
				Status: task.StatusSucceeded, RunID: opts.RunID,
			},
		)
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It(
		"reports a retained failure through status and wait without resubmitting",
		func(ctx context.Context) {
			fixture := newOperationFixture()
			opts := task.CreateOptions{
				Command:     "up",
				WorkspaceID: operationWorkspace,
				RunID:       "run-failure",
			}
			worker := fixture.create(opts)
			framework.ExpectNoError(
				worker.Fail(clierr.Recoverable(errors.New("fixture build failed"))),
			)

			for _, verb := range []string{statusVerb, waitVerb} {
				got := fixture.run(ctx, workspaceCommand, operationCommand, verb, worker.ID())
				fixture.expectFailure(got, "BUILD_FAILED_RECOVERABLE")
				gomega.Expect(got.stdout).To(gomega.BeEmpty())
				gomega.Expect(lastObject(got.stderr)["context"]).
					To(gomega.HaveKeyWithValue(operationRunID, opts.RunID))
			}
			fixture.expectOnlyOperation(
				fixture.succeed(ctx, workspaceCommand, operationCommand, listVerb),
				task.State{
					ID: worker.ID(), WorkspaceID: opts.WorkspaceID, Command: opts.Command,
					Status: task.StatusFailed, RunID: opts.RunID,
				},
			)
		},
		ginkgo.SpecTimeout(framework.TimeoutShort()),
	)
})
