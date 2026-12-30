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
			current := workspacelogs.StartSessionIn(store, workspacelogs.SessionOptions{
				Run: spec, Location: workspacelogs.LocationHost,
			})
			gomega.Expect(current).NotTo(gomega.BeNil())
			current.Finish(nil, true)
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
			args := []string{"workspace", "setup-status", ws.ID, "--result-format=json", "--run"}
			verdict, err := f.ExecCommandJSON(ctx, append(args, current.RunID))
			framework.ExpectNoError(err)
			gomega.Expect(verdict).To(gomega.HaveKeyWithValue("passed", true))
			gomega.Expect(verdict).To(gomega.HaveKeyWithValue("runId", current.RunID))
			statusArgs := []string{
				"workspace", "setup-status", ws.ID, "--result-format=plain", "--run",
			}
			text, _, err := f.ExecCommandCapture(ctx, append(statusArgs, current.RunID))
			framework.ExpectNoError(err)
			gomega.Expect(text).To(gomega.HavePrefix("Passed:"))
			gomega.Expect(text).To(gomega.ContainSubstring(
				"devsy workspace logs offline --source setup --run " + current.RunID))
			gomega.Expect(text).To(gomega.ContainSubstring("failed=0 unresolved=0"))
			spec.WorkspaceUID = ws.UID
			failed, err := store.CreateRun(spec)
			framework.ExpectNoError(err)
			framework.ExpectNoError(
				store.SetCommandState(failed.RunID, workspacelogs.CommandFailed),
			)
			text, _, err = f.ExecCommandCapture(ctx, append(statusArgs, failed.RunID))
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(text).To(gomega.HavePrefix("Failed:"))
			gomega.Expect(text).To(gomega.ContainSubstring("--run " + failed.RunID))
			pending, err := store.CreateRun(spec)
			framework.ExpectNoError(err)
			text, _, err = f.ExecCommandCapture(ctx, append(statusArgs, pending.RunID))
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(text).To(gomega.HavePrefix("Incomplete:"))
			gomega.Expect(text).To(gomega.ContainSubstring("--run " + pending.RunID))
			_, _, err = f.ExecCommandCapture(ctx, append(args, prior.RunID))
			gomega.Expect(err).To(gomega.HaveOccurred())
			_, err = f.DevsySetupLogsRead(ctx, ws.ID, "--run", prior.RunID)
			gomega.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("another workspace")))
		},
		ginkgo.SpecTimeout(framework.TimeoutShort()),
	)
})
