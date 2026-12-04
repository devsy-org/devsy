package up

import "github.com/onsi/ginkgo/v2"

var _ = ginkgo.Describe(
	podmanDescribeTitle,
	ginkgo.Label("up-provider-podman-rootless-lifecycle"),
	func() {
		withPodmanSuite(rootlessPodmanSuiteConfig(), func(env *podmanSuiteEnv) {
			ginkgo.Context("lifecycle commands", func() {
				env.registerLifecyclePart1Specs()
				env.registerLifecyclePart2Specs()
			})
		})
	},
)
