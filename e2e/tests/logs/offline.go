package logs

import (
	"context"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("offline setup selection", ginkgo.Label("logs", "setup-logs"), func() {
	ginkgo.It(
		"lists and reads saved runs without the original provider",
		func(ctx context.Context) {
			t := ginkgo.GinkgoT()
			t.Setenv(config.EnvHome, t.TempDir())
			t.Setenv(config.EnvConfig, "")
			t.Setenv("DEVSY_CONTEXT", defaultContext)
			config.ResetPathManager()
			ginkgo.DeferCleanup(config.ResetPathManager)
			ws := &provider.Workspace{
				ID: "offline", UID: "current-uid", Context: defaultContext,
				Provider: provider.WorkspaceProviderConfig{Name: "provider-removed"},
			}
			framework.ExpectNoError(provider.SaveWorkspaceConfig(ws))
			store, err := workspacelogs.OpenDefault()
			framework.ExpectNoError(err)
			spec := workspacelogs.RunSpec{
				Context:            defaultContext,
				WorkspaceUID:       ws.UID,
				WorkspaceIDAtStart: ws.ID,
				Command:            "up",
			}
			current, err := store.CreateRun(spec)
			framework.ExpectNoError(err)
			framework.ExpectNoError(store.SealDiscovery(current.RunID))
			spec.WorkspaceUID = "prior-uid"
			prior, err := store.CreateRun(spec)
			framework.ExpectNoError(err)
			f := framework.NewDefaultFramework("bin")
			listed, err := f.DevsySetupRuns(ctx, ws.ID)
			framework.ExpectNoError(err)
			gomega.Expect(listed.Runs).To(gomega.HaveLen(1))
			gomega.Expect(listed.Runs[0].RunID).To(gomega.Equal(current.RunID))
			latest, err := f.DevsySetupLogsRead(ctx, ws.ID)
			framework.ExpectNoError(err)
			gomega.Expect(latest.Run.RunID).To(gomega.Equal(current.RunID))
			_, err = f.DevsySetupLogsRead(ctx, ws.ID, "--run", prior.RunID)
			gomega.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("another workspace")))
		},
		ginkgo.SpecTimeout(framework.TimeoutShort()),
	)
})
