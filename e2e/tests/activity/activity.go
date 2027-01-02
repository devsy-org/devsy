package activity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	devcontainer = `{"image": "mcr.microsoft.com/devcontainers/base:alpine"}`
	workspace    = "activity-e2e"
	argument     = "not-to-be-recorded"
)

type detail struct {
	Program string `json:"program"`
}

type event struct {
	Seq    int    `json:"seq"`
	Kind   string `json:"kind"`
	Detail detail `json:"detail"`
}

type page struct {
	Next   int     `json:"next"`
	Events []event `json:"events"`
}

var _ = ginkgo.Describe(
	"devsy activity test suite",
	ginkgo.Label("activity"),
	func() {
		ginkgo.It(
			"records what happened to a workspace without command arguments",
			ginkgo.SpecTimeout(framework.TimeoutLong()),
			func(ctx context.Context) {
				initialDir, err := os.Getwd()
				framework.ExpectNoError(err)
				f := framework.NewDefaultFramework(initialDir + "/bin")
				_ = f.DevsyProviderAddDocker(ctx, "docker")
				framework.ExpectNoError(f.DevsyProviderUse(ctx, "docker"))

				dir := ginkgo.GinkgoT().TempDir()
				config := filepath.Join(dir, ".devcontainer", "devcontainer.json")
				framework.ExpectNoError(os.MkdirAll(filepath.Dir(config), 0o750))
				framework.ExpectNoError(os.WriteFile(config, []byte(devcontainer), 0o600))
				run := func(ctx context.Context, args ...string) string {
					stdout, stderr, err := f.ExecCommandCapture(ctx, args)
					framework.ExpectNoError(err, "devsy %v: %s %s", args, stdout, stderr)
					return stdout
				}
				run(ctx, "workspace", "up", dir, "--id", workspace, "--ide", "none", "--trust")
				ginkgo.DeferCleanup(func(ctx context.Context) {
					_ = f.DevsyWorkspaceDelete(ctx, workspace)
				}, ginkgo.NodeTimeout(time.Minute))
				run(ctx, "workspace", "exec", workspace, "--", "echo", argument)
				run(ctx, "workspace", "stop", workspace)
				run(ctx, "workspace", "delete", workspace)

				listed := run(ctx, "activity", "list", "--workspace", workspace,
					"--result-format", "json")
				var recorded page
				framework.ExpectNoError(json.Unmarshal([]byte(listed), &recorded), listed)
				kinds := map[string]bool{}
				for _, event := range recorded.Events {
					kinds[event.Kind] = true
				}
				gomega.Expect(kinds).To(gomega.HaveKey("workspace.create"))
				gomega.Expect(kinds).To(gomega.HaveKey("workspace.start"))
				gomega.Expect(kinds).To(gomega.HaveKey("command.run"))
				gomega.Expect(kinds).To(gomega.HaveKey("workspace.stop"))
				gomega.Expect(kinds).To(gomega.HaveKey("workspace.delete"))
				gomega.Expect(listed).To(gomega.ContainSubstring(`"program":"echo"`))
				gomega.Expect(listed).NotTo(gomega.ContainSubstring(argument))
			},
		)
	},
)
