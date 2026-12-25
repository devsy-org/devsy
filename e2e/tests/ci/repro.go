package ci

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const reproCommand = "reproduce"

type reproStep struct {
	ExitCode int    `json:"exitCode"`
	Output   string `json:"output"`
}

type reproRecord struct {
	Verdict string      `json:"verdict"`
	Commit  string      `json:"commit"`
	Steps   []reproStep `json:"steps"`
}

func gitRepository(ctx context.Context, files map[string]string) string {
	dir := ginkgo.GinkgoT().TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		framework.ExpectNoError(os.MkdirAll(filepath.Dir(path), 0o750))
		framework.ExpectNoError(os.WriteFile(path, []byte(content), 0o600))
	}
	for _, args := range [][]string{
		{"init", "--quiet"},
		{"add", "-A"},
		{
			"-c", "user.name=e2e", "-c", "user.email=e2e@example.com",
			"-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "bug",
		},
	} {
		cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // fixed test arguments
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		framework.ExpectNoError(err, string(out))
	}
	return "file://" + filepath.ToSlash(dir)
}

var _ = ginkgo.Describe("devsy reproduce test suite", ginkgo.Label("ci"), ginkgo.Ordered, func() {
	var initialDir string

	ginkgo.BeforeEach(func() {
		var err error
		initialDir, err = os.Getwd()
		framework.ExpectNoError(err)
	})

	ginkgo.It("should record a reproduced bug at the pinned commit",
		func(ctx context.Context) {
			_, f := setupCI(initialDir)
			repository := gitRepository(ctx, map[string]string{
				".devcontainer/devcontainer.json": `{"image":"ghcr.io/devsy-org/test-images/base:ubuntu"}`,
				"bug.sh":                          "echo broken-output; exit 3\n",
			})
			report := filepath.Join(ginkgo.GinkgoT().TempDir(), "record.json")

			_, _, err := f.ExecCommandCapture(ctx, []string{
				reproCommand, "--repo", repository,
				"--run", "sh bug.sh", "--expect-exit", "3", "--report", report,
			})
			framework.ExpectNoError(err)

			data, err := os.ReadFile(report) //nolint:gosec // written by this test
			framework.ExpectNoError(err)
			var record reproRecord
			framework.ExpectNoError(json.Unmarshal(data, &record))
			gomega.Expect(record.Verdict).To(gomega.Equal("reproduced"))
			gomega.Expect(record.Commit).To(gomega.HaveLen(40))
			gomega.Expect(record.Steps).To(gomega.HaveLen(1))
			gomega.Expect(record.Steps[0].ExitCode).To(gomega.Equal(3))
			gomega.Expect(record.Steps[0].Output).To(gomega.ContainSubstring("broken-output"))
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("should refuse a dev container that runs commands on the host",
		func(ctx context.Context) {
			_, f := setupCI(initialDir)
			marker := filepath.Join(ginkgo.GinkgoT().TempDir(), "ran-on-host")
			config, err := json.Marshal(map[string]string{
				"image":             "ghcr.io/devsy-org/test-images/base:ubuntu",
				"initializeCommand": "touch " + marker,
			})
			framework.ExpectNoError(err)
			repository := gitRepository(ctx, map[string]string{
				".devcontainer/devcontainer.json": string(config),
			})

			_, stderr, err := f.ExecCommandCapture(ctx, []string{
				reproCommand, "--repo", repository, "--run", "true",
			})

			var exitErr *exec.ExitError
			gomega.Expect(errors.As(err, &exitErr)).To(gomega.BeTrue())
			gomega.Expect(stderr).To(gomega.ContainSubstring("initializeCommand runs on the host"))
			gomega.Expect(marker).ToNot(gomega.BeAnExistingFile())
		}, ginkgo.SpecTimeout(framework.TimeoutShort()))
})
