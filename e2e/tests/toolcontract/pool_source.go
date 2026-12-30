package toolcontract

import (
	"context"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("pool source checks", ginkgo.Label("tool-contract"), func() {
	ginkgo.It(
		"checks local dev container files without cloning or building",
		func(ctx context.Context) {
			t := ginkgo.GinkgoT()
			home := t.TempDir()
			t.Setenv("DEVSY_HOME", home)
			t.Setenv("XDG_RUNTIME_DIR", "")
			t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(home, "absent.sock"))
			project := filepath.Join(home, "repo")
			dir := filepath.Join(project, ".devcontainer")
			framework.ExpectNoError(os.MkdirAll(dir, 0o700))
			file := filepath.Join(home, "pool.yaml")
			framework.ExpectNoError(os.WriteFile(file, []byte(`apiVersion: devsy.sh/v1alpha1
kind: Pool
metadata: {name: builds}
spec:
  source: {repo: https://example.test/absent}
  provider: {name: docker}
  agents: {check: {command: [npm, test]}}
`), 0o600))
			config := filepath.Join(dir, "devcontainer.json")
			framework.ExpectNoError(os.WriteFile(config, []byte(`{"extends":"base.json"}`), 0o600))
			parent := filepath.Join(dir, "base.json")
			framework.ExpectNoError(os.WriteFile(parent, []byte(`{"image":"local:absent"}`), 0o600))
			f := framework.NewDefaultFramework("bin")
			caller := tool{binary: filepath.Join(f.DevsyBinDir, f.DevsyBinName)}
			validate := []string{poolCommand, "validate", "-f", file}
			args := append(validate, "--check-source", project)
			out := caller.succeed(ctx, args...)
			gomega.Expect(decode[map[string]any](out)).
				To(gomega.HaveKeyWithValue("sourceChecked", true))
			framework.ExpectNoError(
				os.WriteFile(parent, []byte(`{"dockerComposeFile":"compose.yml"}`), 0o600),
			)
			got := caller.run(ctx, args...)
			gomega.Expect(got.exit).NotTo(gomega.BeZero())
			gomega.Expect(got.stdout).To(gomega.BeEmpty())
			gomega.Expect(got.stderr).To(gomega.ContainSubstring("dockerComposeFile"))
			empty := caller.run(ctx, append(validate, "--check-source=")...)
			gomega.Expect(empty.exit).NotTo(gomega.BeZero())
			gomega.Expect(empty.stderr).To(gomega.ContainSubstring("requires a directory"))
		},
	)
})
