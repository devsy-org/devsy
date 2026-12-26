package limit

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
	workspace    = "limit-e2e"
	secret       = "sk-ant-e2e-not-a-real-key" // #nosec G101
	probe        = `echo "key=$ANTHROPIC_API_KEY"; ` +
		`routes=$(ip route) && ! printf '%s\n' "$routes" | grep -q '^default ' && ` +
		`echo no-default-route; ` +
		`curl -sS -m 10 -o /dev/null https://github.com 2>&1 || true`
)

type limitView struct {
	Limited bool      `json:"limited"`
	Keys    []string  `json:"keys"`
	Refused []refusal `json:"refused"`
}

type refusal struct {
	Host string `json:"host"`
}

var _ = ginkgo.Describe(
	"devsy workspace limit test suite",
	ginkgo.Label("limit"),
	func() {
		ginkgo.It(
			"keeps a key and the open network out of a workspace until the limit is removed",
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
					return stdout + stderr
				}
				run(ctx, "workspace", "up", dir, "--id", workspace, "--ide", "none")
				ginkgo.DeferCleanup(func(ctx context.Context) {
					framework.ExpectNoError(f.DevsyWorkspaceDelete(ctx, workspace))
				}, ginkgo.NodeTimeout(time.Minute))

				ginkgo.GinkgoT().Setenv("ANTHROPIC_API_KEY", secret)
				run(ctx, "workspace", "limit", workspace, "--key", "anthropic")

				inside := run(ctx, "workspace", "exec", workspace, "--", "sh", "-c", probe)
				gomega.Expect(inside).To(gomega.ContainSubstring("key=devsy-holds-this-key"))
				gomega.Expect(inside).To(gomega.ContainSubstring("response 403"))
				gomega.Expect(inside).To(gomega.ContainSubstring("no-default-route"))
				gomega.Expect(inside).NotTo(gomega.ContainSubstring(secret))

				var view limitView
				shown, _, err := f.ExecCommandCapture(ctx,
					[]string{"workspace", "limit", workspace, "--result-format", "json"})
				framework.ExpectNoError(err)
				framework.ExpectNoError(json.Unmarshal([]byte(shown), &view), shown)
				gomega.Expect(view.Limited).To(gomega.BeTrue())
				gomega.Expect(view.Keys).To(gomega.Equal([]string{"anthropic"}))
				gomega.Expect(view.Refused).NotTo(gomega.BeEmpty())
				gomega.Expect(view.Refused[0].Host).To(gomega.Equal("github.com"))

				run(ctx, "workspace", "limit", workspace, "--off")
				after := run(ctx, "workspace", "exec", workspace, "--", "sh", "-c",
					`echo "key=$ANTHROPIC_API_KEY"; ip route | grep default`)
				gomega.Expect(after).To(gomega.ContainSubstring("default via"))
				gomega.Expect(after).NotTo(gomega.ContainSubstring("devsy-holds-this-key"))
			},
		)
	},
)
