package up

import "github.com/onsi/ginkgo/v2"

var _ = ginkgo.Describe(
	podmanDescribeTitle,
	ginkgo.Label("up-provider-podman-rootful-basic"),
	func() {
		withPodmanSuite(rootfulPodmanSuiteConfig(), func(env *podmanSuiteEnv) {
			env.registerBasicAndBuildSpecs(nil)
			env.registerExecAndCleanupSpecs()
		})
	},
)
