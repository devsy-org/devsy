package toolcontract

import (
	"context"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/task"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("waiting for a workspace operation", ginkgo.Label("tool-contract"), func() {
	ginkgo.It("can time out and wait again for the same run", func(ctx context.Context) {
		t := ginkgo.GinkgoT()
		t.Setenv(config.EnvHome, t.TempDir())
		t.Setenv(config.EnvUI, "")
		config.ResetPathManager()
		ginkgo.DeferCleanup(config.ResetPathManager)
		store, err := task.NewStore()
		framework.ExpectNoError(err)
		worker, err := store.Create(task.CreateOptions{Command: "up", RunID: "build-42"})
		framework.ExpectNoError(err)
		framework.ExpectNoError(worker.HoldWorkerLock())
		ginkgo.DeferCleanup(worker.ReleaseWorkerLock)
		f := framework.NewDefaultFramework("bin")
		caller := tool{binary: filepath.Join(f.DevsyBinDir, f.DevsyBinName)}
		args := []string{"workspace", "operation", "wait", worker.ID()}
		got := caller.run(ctx, append(args, "--timeout=100ms")...)
		gomega.Expect(got.exit).To(gomega.Equal(1), got.stderr)
		gomega.Expect(got.stdout).To(gomega.BeEmpty())
		gomega.Expect(lastObject(got.stderr)["code"]).To(gomega.Equal("deadline_exceeded"))
		framework.ExpectNoError(worker.Succeed(nil))
		result := decode[map[string]any](caller.succeed(ctx, args...))
		gomega.Expect(result["kind"]).To(gomega.Equal("result"))
		gomega.Expect(result["runId"]).To(gomega.Equal("build-42"))
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))
})
