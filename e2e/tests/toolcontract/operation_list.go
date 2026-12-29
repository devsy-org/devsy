package toolcontract

import (
	"context"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/task"
	"github.com/devsy-org/devsy/internal/toolcontract"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	workspaceCommand   = "workspace"
	operationCommand   = "operation"
	listVerb           = "list"
	statusVerb         = "status"
	waitVerb           = "wait"
	operationWorkspace = "service"
	operationRunID     = "runId"
)

var _ = ginkgo.Describe("workspace operation discovery", ginkgo.Label("tool-contract"), func() {
	ginkgo.It("finds retained operations for an exact workspace ID", func(ctx context.Context) {
		fixture := newOperationFixture()
		opts := task.CreateOptions{
			Command:     "up",
			WorkspaceID: operationWorkspace,
			RunID:       "run-service",
		}
		kept := fixture.create(opts)
		framework.ExpectNoError(kept.Succeed(nil))
		fixture.create(
			task.CreateOptions{Command: "up", WorkspaceID: "service-two", RunID: "run-other"},
		)
		list := []string{workspaceCommand, operationCommand, listVerb, "--workspace"}
		fixture.expectOnlyOperation(
			fixture.succeed(ctx, append(list, opts.WorkspaceID)...),
			task.State{
				ID: kept.ID(), WorkspaceID: opts.WorkspaceID, Command: opts.Command,
				Status: task.StatusSucceeded, RunID: opts.RunID,
			},
		)
		gomega.Expect(fixture.succeed(ctx, append(list, "absent")...)).To(gomega.MatchJSON("[]"))
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))
})

type operationFixture struct {
	tool
	store *task.Store
}

func newOperationFixture() operationFixture {
	t := ginkgo.GinkgoT()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(config.EnvHome, home)
	t.Setenv(config.EnvConfig, "")
	t.Setenv(config.EnvUI, "")
	t.Setenv(config.EnvDisableTelemetry, config.BoolTrue)
	config.ResetPathManager()
	ginkgo.DeferCleanup(config.ResetPathManager)
	store, err := task.NewStore()
	framework.ExpectNoError(err)
	contract, err := toolcontract.Load()
	framework.ExpectNoError(err)
	f := framework.NewDefaultFramework("bin")
	return operationFixture{
		binary: filepath.Join(f.DevsyBinDir, f.DevsyBinName), contract: contract,
		store: store,
	}
}

func (f *operationFixture) create(opts task.CreateOptions) *task.Task {
	worker, err := f.store.Create(opts)
	framework.ExpectNoError(err)
	return worker
}

func (f *operationFixture) expectOnlyOperation(stdout string, want task.State) {
	rows := decode[[]map[string]any](stdout)
	gomega.ExpectWithOffset(1, rows).To(gomega.HaveLen(1))
	row := rows[0]
	f.expectOutput("operationState", row)
	gomega.ExpectWithOffset(1, row).To(gomega.HaveKeyWithValue("id", want.ID))
	gomega.ExpectWithOffset(1, row).To(gomega.HaveKeyWithValue("workspaceId", want.WorkspaceID))
	gomega.ExpectWithOffset(1, row).To(gomega.HaveKeyWithValue("command", want.Command))
	gomega.ExpectWithOffset(1, row).To(gomega.HaveKeyWithValue("status", string(want.Status)))
	gomega.ExpectWithOffset(1, row).To(gomega.HaveKeyWithValue(operationRunID, want.RunID))
}
