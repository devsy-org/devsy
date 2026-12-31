package configread

import (
	"context"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe(
	"config read nested variable inheritance",
	ginkgo.Label("config-read"),
	func() {
		ginkgo.It(
			"resolves a parent variable against its declaring directory",
			func(ctx context.Context) {
				initialDir, err := os.Getwd()
				framework.ExpectNoError(err)
				f := framework.NewDefaultFramework(filepath.Join(initialDir, "bin"))
				dir := ginkgo.GinkgoT().TempDir()
				writePlanFixture(dir, ".devcontainer.json", `{"extends":"profiles/profile.json"}`)
				writePlanFixture(
					dir,
					"profiles/profile.json",
					`{"extends":"./${localEnv:DEVSY_READ_NESTED_BASE:base-local}.json"}`,
				)
				writePlanFixture(dir, "profiles/base-local.json", `{"image":"example:fallback"}`)
				writePlanFixture(dir, "profiles/explicit.json", `{"image":"example:explicit"}`)
				ginkgo.GinkgoT().Setenv("DEVSY_READ_NESTED_BASE", "")
				framework.ExpectNoError(os.Unsetenv("DEVSY_READ_NESTED_BASE"))
				args := []string{cmdConfig, cmdRead, workspaceFolder, dir}
				fallback, err := f.ExecCommandJSON(ctx, args)
				framework.ExpectNoError(err)
				gomega.Expect(fallback["configuration"]).
					To(gomega.HaveKeyWithValue("image", "example:fallback"))
				ginkgo.GinkgoT().Setenv("DEVSY_READ_NESTED_BASE", "explicit")
				explicit, err := f.ExecCommandJSON(ctx, args)
				framework.ExpectNoError(err)
				gomega.Expect(explicit["configuration"]).
					To(gomega.HaveKeyWithValue("image", "example:explicit"))
			},
			ginkgo.SpecTimeout(framework.TimeoutShort()),
		)
	},
)
