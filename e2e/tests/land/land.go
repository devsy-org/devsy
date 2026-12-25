package land

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	sharedBranch = "team/shop"
	checks       = `{"test": "! { test -e discount.txt && test -e tax.txt && ! test -e both.txt; }"}`
	devcontainer = `{"image": "mcr.microsoft.com/devcontainers/base:alpine"}`
)

type record struct {
	Outcome string    `json:"outcome"`
	Check   string    `json:"check"`
	Reason  string    `json:"reason"`
	Advice  string    `json:"advice"`
	Since   []landing `json:"addedSinceYourBase"`
}

type landing struct {
	Task string `json:"task"`
	Goal string `json:"goal"`
}

type project struct {
	dir string
}

func (p project) git(ctx context.Context, args ...string) string {
	//nolint:gosec // e2e harness runs git with its own arguments
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = p.dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=e2e", "GIT_AUTHOR_EMAIL=e2e@devsy.invalid",
		"GIT_COMMITTER_NAME=e2e", "GIT_COMMITTER_EMAIL=e2e@devsy.invalid")
	out, err := cmd.CombinedOutput()
	framework.ExpectNoError(err, "git %v: %s", args, string(out))
	return string(out)
}

func (p project) write(name, content string) {
	path := filepath.Join(p.dir, name)
	framework.ExpectNoError(os.MkdirAll(filepath.Dir(path), 0o750))
	framework.ExpectNoError(os.WriteFile(path, []byte(content), 0o600))
}

func (p project) commit(ctx context.Context, message string) {
	p.git(ctx, "add", "-A")
	p.git(ctx, "-c", "commit.gpgsign=false", "commit", "-q", "-m", message)
}

func (p project) work(ctx context.Context, task, from string, files map[string]string) {
	p.git(ctx, "checkout", "-q", "-B", "work/"+task, from)
	for name, content := range files {
		p.write(name, content)
	}
	p.commit(ctx, task)
	p.git(ctx, "checkout", "-q", "main")
}

func (p project) land(
	ctx context.Context,
	f *framework.Framework,
	task string,
	extra ...string,
) record {
	args := append([]string{
		"branch", "merge", "work/" + task, "--source", p.dir, "--into", sharedBranch,
		"--task", task, "--goal", "goal of " + task, "--turn", "0", "--result-format", "json",
	}, extra...)
	stdout, stderr, _ := f.ExecCommandCapture(ctx, args)
	var answer record
	framework.ExpectNoError(
		json.Unmarshal([]byte(stdout), &answer),
		"devsy branch merge printed: %s %s",
		stdout,
		stderr,
	)
	return answer
}

var _ = ginkgo.Describe(
	"devsy branch merge test suite",
	ginkgo.Label("land"),
	ginkgo.Ordered,
	func() {
		var initialDir string

		ginkgo.BeforeEach(func() {
			var err error
			initialDir, err = os.Getwd()
			framework.ExpectNoError(err)
		})

		ginkgo.It("adds results one at a time and sends back one that fails with the others",
			ginkgo.SpecTimeout(framework.TimeoutLong()),
			func(ctx context.Context) {
				f := framework.NewDefaultFramework(initialDir + "/bin")
				_ = f.DevsyProviderAddDocker(ctx, "docker")
				framework.ExpectNoError(f.DevsyProviderUse(ctx, "docker"))

				p := project{dir: ginkgo.GinkgoT().TempDir()}
				p.git(ctx, "init", "-q", "-b", "main")
				p.write(".devsy/delivery.json", checks)
				p.write(".devcontainer/devcontainer.json", devcontainer)
				p.commit(ctx, "start")
				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					_, _, _ = f.ExecCommandCapture(cleanupCtx, []string{
						"branch",
						"merge",
						"--source",
						p.dir,
						"--into",
						sharedBranch,
						"--remove-workspace",
					})
				})

				p.work(ctx, "discount", "main", map[string]string{"discount.txt": "d\n"})
				p.work(ctx, "tax", "main", map[string]string{"tax.txt": "t\n"})

				first := p.land(ctx, f, "discount", "--from", "main")
				gomega.Expect(first.Outcome).To(gomega.Equal("added"), first.Reason)
				tip := p.git(ctx, "rev-parse", sharedBranch)

				second := p.land(ctx, f, "tax")
				gomega.Expect(second.Outcome).To(gomega.Equal("fails_combined"), second.Reason)
				gomega.Expect(second.Check).To(gomega.Equal("test"))
				gomega.Expect(second.Since).To(gomega.HaveLen(1))
				gomega.Expect(second.Since[0].Task).To(gomega.Equal("discount"))
				gomega.Expect(second.Advice).NotTo(gomega.BeEmpty())
				gomega.Expect(p.git(ctx, "rev-parse", sharedBranch)).To(gomega.Equal(tip))

				p.work(
					ctx,
					"tax",
					sharedBranch,
					map[string]string{"tax.txt": "t\n", "both.txt": "b\n"},
				)
				third := p.land(ctx, f, "tax")
				gomega.Expect(third.Outcome).To(gomega.Equal("added"), third.Reason)
				_ = p.git(ctx, "merge-base", "--is-ancestor", tip[:40], sharedBranch)
				gomega.Expect(p.git(ctx, "status", "--porcelain")).To(gomega.BeEmpty())
			})
	},
)
