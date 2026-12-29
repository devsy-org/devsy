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

var _ = ginkgo.Describe("workspace operation discovery", ginkgo.Label("tool-contract"), func() {
	ginkgo.It("finds retained operations for an exact workspace ID", func(ctx context.Context) {
		ginkgo.GinkgoT().Setenv(config.EnvHome, ginkgo.GinkgoT().TempDir())
		config.ResetPathManager()
		ginkgo.DeferCleanup(config.ResetPathManager)
		store, err := task.NewStore()
		framework.ExpectNoError(err)
		kept, err := store.Create(task.CreateOptions{Command: "up", WorkspaceID: "service"})
		framework.ExpectNoError(err)
		framework.ExpectNoError(kept.Succeed(nil))
		_, err = store.Create(task.CreateOptions{Command: "up", WorkspaceID: "service-two"})
		framework.ExpectNoError(err)
		f := framework.NewDefaultFramework("bin")
		caller := tool{binary: filepath.Join(f.DevsyBinDir, f.DevsyBinName)}
		const listVerb = "list"
		list := []string{"workspace", "operation", listVerb, "--workspace"}
		rows := decode[[]task.State](caller.succeed(ctx, append(list, "service")...))
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].ID).To(gomega.Equal(kept.ID()))
		gomega.Expect(rows[0].Status).To(gomega.Equal(task.StatusSucceeded))
		gomega.Expect(caller.succeed(ctx, append(list, "absent")...)).To(gomega.MatchJSON("[]"))
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))
})
