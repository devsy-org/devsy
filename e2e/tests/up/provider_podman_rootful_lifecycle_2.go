package up

import "github.com/onsi/ginkgo/v2"

var _ = ginkgo.Describe(
	podmanDescribeTitle,
	ginkgo.Label("up-provider-podman-rootful-lifecycle-2"),
	func() {
		withPodmanSuite(rootfulPodmanSuiteConfig(), func(env *podmanSuiteEnv) {
			ginkgo.Context("lifecycle commands", func() {
				env.registerLifecyclePart2Specs()
			})
		})
	},
)
