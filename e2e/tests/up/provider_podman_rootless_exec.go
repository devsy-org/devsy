package up

import "github.com/onsi/ginkgo/v2"

var _ = ginkgo.Describe(
	podmanDescribeTitle,
	ginkgo.Label("up-provider-podman-rootless-exec"),
	func() {
		withPodmanSuite(rootlessPodmanSuiteConfig(), func(env *podmanSuiteEnv) {
			env.registerExecAndCleanupSpecs()
		})
	},
)
