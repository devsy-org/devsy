package up

import "github.com/onsi/ginkgo/v2"

var _ = ginkgo.Describe(
	podmanDescribeTitle,
	ginkgo.Label("up-provider-podman-rootful-features"),
	func() {
		withPodmanSuite(rootfulPodmanSuiteConfig(), func(env *podmanSuiteEnv) {
			env.registerFeaturesSpecs()
		})
	},
)
