package goal

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/goal"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	contract = `{"build": "mkdir -p dist && cp src/*.html dist/", "output": "dist",` +
		` "pages": ["/index.html", "/about.html"], "viewports": ["390x844"]}`
	devcontainer = `{"image": "mcr.microsoft.com/devcontainers/base:alpine"}`
	home         = "<!doctype html><html><head><title>Shop</title></head><body><h1>Welcome</h1></body></html>\n"
	about        = "<!doctype html><html><head><title>About</title></head><body><p>About us</p></body></html>\n"
	check        = `greeting=curl -fsS "$DEVSY_URL/index.html" | grep -q "Hello there"`
	writer       = "standin"
)

type project struct {
	dir   string
	state string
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
	return strings.TrimSpace(string(out))
}

func (p project) write(name, content string) {
	path := filepath.Join(p.dir, name)
	framework.ExpectNoError(os.MkdirAll(filepath.Dir(path), 0o750))
	framework.ExpectNoError(os.WriteFile(path, []byte(content), 0o600))
}

func newProject(ctx context.Context) project {
	p := project{dir: ginkgo.GinkgoT().TempDir(), state: ginkgo.GinkgoT().TempDir()}
	p.git(ctx, "init", "-q", "-b", "main")
	p.write(".devsy/delivery.json", contract)
	p.write(".devcontainer/devcontainer.json", devcontainer)
	p.write("src/index.html", home)
	p.write("src/about.html", about)
	p.git(ctx, "add", "-A")
	p.git(ctx, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "start")
	return p
}

func (p project) run(ctx context.Context, f *framework.Framework, name, agent string) goal.Record {
	stdout, stderr, _ := f.ExecCommandCapture(ctx, []string{
		"agent", "run", "--source", p.dir, "--name", name, "--attempts", "1", "--state", p.state,
		"--goal", "Greet visitors with Hello there on the home page",
		"--agent", writer + "=" + agent, "--check", check, "--page", "/index.html",
		"--result-format", "json",
	})
	var record goal.Record
	framework.ExpectNoError(
		json.Unmarshal([]byte(stdout), &record),
		"devsy agent run printed: %s %s", stdout, stderr,
	)
	return record
}

var _ = ginkgo.Describe(
	"devsy agent run test suite",
	ginkgo.Label("goal"),
	ginkgo.Ordered,
	func() {
		var initialDir string

		ginkgo.BeforeEach(func() {
			var err error
			initialDir, err = os.Getwd()
			framework.ExpectNoError(err)
			if _, err := goal.Browser(); err != nil {
				ginkgo.Skip(err.Error())
			}
		})

		ginkgo.It(
			"delivers a change that passes every check and rejects one that changes another page",
			ginkgo.SpecTimeout(framework.TimeoutLong()),
			func(ctx context.Context) {
				f := framework.NewDefaultFramework(initialDir + "/bin")
				_ = f.DevsyProviderAddDocker(ctx, "docker")
				framework.ExpectNoError(f.DevsyProviderUse(ctx, "docker"))
				p := newProject(ctx)
				base := p.git(ctx, "rev-parse", "main")

				good := p.run(ctx, f, "greeting", `sed -i "s/Welcome/Hello there/" src/index.html`)
				gomega.Expect(good.Outcome).To(gomega.Equal(goal.OutcomeDelivered), good.Reason)
				gomega.Expect(p.git(ctx, "rev-parse", "goal/greeting")).
					To(gomega.Equal(good.Commit))
				gomega.Expect(p.git(ctx, "rev-parse", "main")).To(gomega.Equal(base))
				for _, gate := range good.Gates {
					gomega.Expect(gate.Checker).NotTo(gomega.Equal(writer), gate.Name)
				}
				stdout, stderr, err := f.ExecCommandCapture(
					ctx,
					[]string{"agent", "verify", good.EvidenceDir},
				)
				framework.ExpectNoError(err, "devsy agent verify printed: %s %s", stdout, stderr)

				bad := p.run(
					ctx,
					f,
					"greeting-and-more",
					`sed -i "s/Welcome/Hello there/" src/index.html && sed -i "s/About us/Gone/" src/about.html`,
				)
				gomega.Expect(bad.Outcome).To(gomega.Equal(goal.OutcomeRejected), bad.Reason)
				gomega.Expect(bad.Reason).To(gomega.ContainSubstring("/about.html"))
				refs := p.git(ctx, "for-each-ref", "--format=%(refname)", "refs/heads/goal/")
				gomega.Expect(refs).To(gomega.Equal("refs/heads/goal/greeting"))
			},
		)
	},
)
