package toolcontract

import (
	"context"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("pool editor schema", ginkgo.Label("tool-contract"), func() {
	ginkgo.It("checks a pool before the first workspace starts", func(ctx context.Context) {
		f := framework.NewDefaultFramework("bin")
		caller := tool{binary: filepath.Join(f.DevsyBinDir, f.DevsyBinName)}
		home := filepath.Join(ginkgo.GinkgoT().TempDir(), "new")
		out := caller.succeed(ctx, "--home", home, "pool", "schema")
		document := decode[jsonschema.Schema](out)
		schema, err := document.Resolve(nil)
		framework.ExpectNoError(err)
		pool := decode[map[string]any](`{
			"apiVersion":"devsy.sh/v1alpha1", "kind":"Pool", "metadata":{"name":"demo"},
			"spec":{"source":{"repo":"https://github.com/acme/api"},"provider":{"name":"docker"},
			"agents":{"test":{"command":["npm","test"]}}}
		}`)
		gomega.Expect(schema.Validate(pool)).To(gomega.Succeed())
		pool["metdata"] = pool["metadata"]
		gomega.Expect(schema.Validate(pool)).To(gomega.HaveOccurred())
	})
})
