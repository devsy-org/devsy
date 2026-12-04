package up

import (
	"context"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe(
	podmanDescribeTitle,
	ginkgo.Label("up-provider-podman-rootless-basic"),
	func() {
		withPodmanSuite(rootlessPodmanSuiteConfig(), func(env *podmanSuiteEnv) {
			env.registerBasicAndBuildSpecs(func() {
				// Regression: rootless podman bind-mounts the workspace folder
				// root-owned, so a non-root remoteUser couldn't chdir into it
				// and the in-container SSH server failed with "fork/exec
				// /usr/bin/bash: permission denied".
				ginkgo.It(
					"should ssh into a workspace with a non-root remoteUser",
					func(ctx context.Context) {
						tempDir := env.upFixture(ctx, "tests/up/testdata/docker-nonroot-user")

						whoami, err := env.f.DevsySSH(ctx, tempDir, "whoami")
						framework.ExpectNoError(err)
						gomega.Expect(strings.TrimSpace(whoami)).To(gomega.Equal("devsyuser"))

						owner, err := env.f.DevsySSH(ctx, tempDir, `stat -c %U "$PWD"`)
						framework.ExpectNoError(err)
						gomega.Expect(strings.TrimSpace(owner)).To(gomega.Equal("devsyuser"),
							"workspace folder should be chowned to the remote user")
					},
					ginkgo.SpecTimeout(framework.TimeoutLong()),
				)
			})
		})
	},
)
