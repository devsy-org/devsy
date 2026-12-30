package logs

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/google/shlex"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	plainInventoryFormat  = "--result-format=plain"
	inventorySkipPlatform = "--skip-platform"
	inventoryWorkspace    = "workspace"
)

var _ = ginkgo.Describe("offline workspace inventory", ginkgo.Label("logs"), func() {
	ginkgo.It(
		"lists saved workspaces and reads a failed run without a provider",
		func(ctx context.Context) {
			t := ginkgo.GinkgoT()
			t.Setenv(config.EnvHome, t.TempDir())
			t.Setenv(config.EnvConfig, "")
			t.Setenv("DEVSY_CONTEXT", defaultContext)
			t.Setenv("TZ", "UTC")
			config.ResetPathManager()
			ginkgo.DeferCleanup(config.ResetPathManager)
			f := framework.NewDefaultFramework("bin")
			out, _, err := f.ExecCommandCapture(
				ctx,
				[]string{inventoryWorkspace, "list", inventorySkipPlatform, plainInventoryFormat},
			)
			framework.ExpectNoError(err)
			gomega.Expect(out).To(gomega.ContainSubstring("No workspaces found"))
			gomega.Expect(out).To(gomega.ContainSubstring("devsy workspace up <source>"))

			expired := types.NewTime(time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC))
			for _, ws := range []*provider.Workspace{
				{
					ID: "ordinary", UID: "ordinary-uid", Context: defaultContext,
					Provider:          provider.WorkspaceProviderConfig{Name: "missing-provider"},
					LastUsedTimestamp: types.Now(),
				},
				{
					ID: "stopped", UID: "stopped-uid", Context: defaultContext,
					DisplayName: "Project label", Provider: provider.WorkspaceProviderConfig{Name: "missing-provider"},
					Source:            provider.WorkspaceSource{LocalFolder: "/project"},
					LastUsedTimestamp: types.Now(), ExpiresAt: &expired, OnExpiry: "delete",
				},
			} {
				framework.ExpectNoError(provider.SaveWorkspaceConfig(ws))
			}
			out, _, err = f.ExecCommandCapture(
				ctx,
				[]string{inventoryWorkspace, "ls", inventorySkipPlatform, plainInventoryFormat},
			)
			framework.ExpectNoError(err)
			gomega.Expect(out).To(gomega.ContainSubstring("ordinary"))
			gomega.Expect(out).To(gomega.ContainSubstring("Project label (stopped)"))
			gomega.Expect(out).To(gomega.ContainSubstring("missing-provider"))
			gomega.Expect(out).
				To(gomega.ContainSubstring("overdue since 2020-01-02T03:04:05Z (DELETE)"))
			gomega.Expect(out).NotTo(gomega.ContainSubstring("passed"))
			gomega.Expect(out).NotTo(gomega.ContainSubstring("Setup"))

			store, err := workspacelogs.OpenDefault()
			framework.ExpectNoError(err)
			session := workspacelogs.StartSessionIn(store, workspacelogs.SessionOptions{
				Run: workspacelogs.RunSpec{
					Context:            defaultContext,
					WorkspaceUID:       "stopped-uid",
					WorkspaceIDAtStart: "stopped",
					Command:            "up",
				},
				Location: workspacelogs.LocationHost,
			})
			gomega.Expect(session).NotTo(gomega.BeNil())
			session.Recorder.Invocation(
				workspacelogs.Invocation{
					ID:    workspacelogs.NewID(),
					Hook:  "postCreateCommand",
					State: workspacelogs.InvocationFailed,
				},
			)
			session.Finish(errors.New("setup failed"), true)
			out, _, err = f.ExecCommandCapture(
				ctx,
				[]string{inventoryWorkspace, "list", inventorySkipPlatform, plainInventoryFormat},
			)
			framework.ExpectNoError(err)
			gomega.Expect(out).To(gomega.ContainSubstring("postCreateCommand failed"))
			var command string
			for line := range strings.SplitSeq(out, "\n") {
				if _, after, found := strings.Cut(line, ": devsy "); found {
					command = "devsy " + after
				}
			}
			args, err := shlex.Split(command)
			framework.ExpectNoError(err)
			gomega.Expect(args).NotTo(gomega.BeEmpty())
			gomega.Expect(args).To(gomega.ContainElement(session.RunID))
			output, _, err := f.ExecCommandCapture(ctx, append(args[1:], plainInventoryFormat))
			framework.ExpectNoError(err)
			gomega.Expect(output).To(gomega.ContainSubstring("postCreateCommand"))
		},
		ginkgo.SpecTimeout(framework.TimeoutShort()),
	)
})
