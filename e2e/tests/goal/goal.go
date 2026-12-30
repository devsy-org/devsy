package goal

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	devcontainer    = `{"image": "mcr.microsoft.com/devcontainers/base:alpine"}`
	home            = "<!doctype html><html><head><title>Shop</title></head><body><h1>Welcome</h1></body></html>\n"
	about           = "<!doctype html><html><head><title>About</title></head><body><p>About us</p></body></html>\n"
	check           = `greeting=curl -fsS "$DEVSY_URL/index.html" | grep -q "Hello there"`
	writer          = "standin"
	agentCommand    = "agent"
	jsonResultFlag  = "--result-format=json"
	verifyCommand   = "verify"
	noStatusFlag    = "--no-status"
	recordFilename  = "record.json"
	checkFilename   = "check.log"
	verificationID  = "review"
	verificationRef = "refs/devsy/goals/" + verificationID + "/evidence"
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
		agentCommand,
		runGoalCommand,
		goalSourceFlag,
		p.dir,
		goalNameFlag,
		name,
		"--attempts",
		"1",
		goalStateFlag,
		p.state,
		goalFlag,
		"Greet visitors with Hello there on the home page",
		goalAgentFlag,
		writer + "=" + agent,
		"--check",
		check,
		"--page",
		"/index.html",
		jsonResultFlag,
	})
	var record goal.Record
	framework.ExpectNoError(
		json.Unmarshal([]byte(stdout), &record),
		"devsy agent run printed: %s %s", stdout, stderr,
	)
	return record
}

func verify(
	ctx context.Context,
	f *framework.Framework,
	record goal.Record,
	wantExit int,
) goal.Verification {
	stdout, stderr, err := f.ExecCommandCapture(ctx, []string{
		agentCommand, verifyCommand, record.EvidenceDir, jsonResultFlag, noStatusFlag,
	})
	if wantExit == 0 {
		framework.ExpectNoError(err, "devsy agent verify: %s", stderr)
	} else {
		exit, ok := errors.AsType[*exec.ExitError](err)
		gomega.Expect(ok).To(gomega.BeTrue(), "devsy agent verify: %v (%s)", err, stderr)
		gomega.Expect(exit.ExitCode()).To(gomega.Equal(wantExit), stderr)
	}
	decoder := json.NewDecoder(strings.NewReader(stdout))
	var verdict goal.Verification
	framework.ExpectNoError(decoder.Decode(&verdict), "devsy agent verify stdout: %s", stdout)
	gomega.Expect(decoder.Decode(new(any))).To(gomega.MatchError(io.EOF), stdout)
	gomega.Expect(verdict.ID).To(gomega.Equal(record.ID))
	gomega.Expect(verdict.Outcome).To(gomega.Equal(record.Outcome))
	return verdict
}

func copyEvidence(record goal.Record, dest *os.Root) []string {
	source, err := os.OpenRoot(record.EvidenceDir)
	framework.ExpectNoError(err)
	defer func() { _ = source.Close() }()
	copyFile := func(path string) {
		data, err := source.ReadFile(path)
		framework.ExpectNoError(err)
		framework.ExpectNoError(dest.MkdirAll(filepath.Dir(path), 0o750))
		framework.ExpectNoError(dest.WriteFile(path, data, 0o600))
	}
	copyFile(recordFilename)
	var paths []string
	for _, gate := range record.Gates {
		for _, evidence := range gate.Evidence {
			copyFile(evidence.Path)
			if len(paths) == 0 || len(paths) == 1 && evidence.Path != paths[0] {
				paths = append(paths, evidence.Path)
			}
		}
	}
	return paths
}

func verifyTamperedCopy(ctx context.Context, f *framework.Framework, record goal.Record) {
	copyDir := ginkgo.GinkgoT().TempDir()
	dest, err := os.OpenRoot(copyDir)
	framework.ExpectNoError(err)
	defer func() { _ = dest.Close() }()
	paths := copyEvidence(record, dest)
	gomega.Expect(paths).To(gomega.HaveLen(2))
	changed, removed := paths[0], paths[1]
	framework.ExpectNoError(dest.WriteFile(changed, []byte("changed\n"), 0o600))
	framework.ExpectNoError(dest.Remove(removed))
	record.EvidenceDir = copyDir
	verdict := verify(ctx, f, record, 2)
	gomega.Expect(verdict.Matches).To(gomega.BeFalse())
	gomega.Expect(verdict.Problems).To(gomega.ContainElements(
		gomega.ContainSubstring("evidence "+changed+" was changed"),
		gomega.ContainSubstring("evidence "+removed+" is missing"),
	))
}

var _ = ginkgo.Describe("delivery verification", ginkgo.Label("goal"), func() {
	ginkgo.It("checks saved delivery requirements over MCP", func(ctx context.Context) {
		p := newProject(ctx)
		base := p.git(ctx, "rev-parse", "HEAD")
		writeDeliveredEvidence(p.dir, base)
		p.git(ctx, "add", recordFilename, checkFilename)
		p.git(ctx, "-c", "commit.gpgsign=false", "commit", "-qm", "save evidence")
		p.git(ctx, "update-ref", verificationRef, "HEAD")
		p.write(checkFilename, "changed outside the saved ref")
		client, err := framework.NewDefaultFramework("bin").StartMCPServer(ctx)
		framework.ExpectNoError(err)
		defer func() { _ = client.Close() }()
		args := map[string]any{
			"repository":     p.dir,
			"goal_id":        verificationID,
			"require_commit": base,
		}
		const tool = "goal_verify"
		out, failed, err := client.CallTool(ctx, tool, args)
		framework.ExpectNoError(err)
		gomega.Expect(failed).To(gomega.BeFalse())
		gomega.Expect(out["accepted"]).To(gomega.BeTrue())
		args["require_commit"] = strings.Repeat("b", 40)
		out, failed, err = client.CallTool(ctx, tool, args)
		framework.ExpectNoError(err)
		gomega.Expect(failed).To(gomega.BeFalse())
		gomega.Expect(out["matches"]).To(gomega.BeTrue())
		gomega.Expect(out["accepted"]).To(gomega.BeFalse())
		args["require_commit"] = ""
		_, failed, err = client.CallTool(ctx, tool, args)
		framework.ExpectNoError(err)
		gomega.Expect(failed).To(gomega.BeTrue())
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))
	ginkgo.It(
		"verifies a local evidence ref without reading the working tree",
		func(ctx context.Context) {
			p := newProject(ctx)
			base := p.git(ctx, "rev-parse", "HEAD")
			writeDeliveredEvidence(p.dir, base)
			p.git(ctx, "add", recordFilename, checkFilename)
			p.git(ctx, "-c", "commit.gpgsign=false", "commit", "-qm", "save evidence")
			p.git(ctx, "update-ref", verificationRef, "HEAD")
			p.write(checkFilename, "uncommitted change")
			before := p.git(ctx, "status", "--porcelain")
			f := framework.NewDefaultFramework("bin")
			args := []string{
				agentCommand,
				verifyCommand,
				p.dir,
				"--from-git=" + verificationID,
				jsonResultFlag,
				noStatusFlag,
				"--require-commit",
			}
			out, stderr, err := f.ExecCommandCapture(ctx, append(args, base))
			framework.ExpectNoError(err, stderr)
			var verdict goal.Verification
			framework.ExpectNoError(json.Unmarshal([]byte(out), &verdict))
			gomega.Expect(verdict.Matches).To(gomega.BeTrue())
			_, _, err = f.ExecCommandCapture(ctx, append(args, strings.Repeat("b", 40)))
			exit, ok := errors.AsType[*exec.ExitError](err)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(exit.ExitCode()).To(gomega.Equal(3))
			gomega.Expect(p.git(ctx, "status", "--porcelain")).To(gomega.Equal(before))
		},
		ginkgo.SpecTimeout(framework.TimeoutShort()),
	)

	ginkgo.It("distinguishes intact rejected evidence from a delivery", func(ctx context.Context) {
		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("DEVSY_HOME", ginkgo.GinkgoT().TempDir())
		record := goal.Record{ID: verificationID, Outcome: goal.OutcomeRejected}
		data, err := json.Marshal(record)
		framework.ExpectNoError(err)
		framework.ExpectNoError(os.WriteFile(filepath.Join(dir, recordFilename), data, 0o600))
		f := framework.NewDefaultFramework("bin")
		record.EvidenceDir = dir
		before := verify(ctx, f, record, 0)
		stdout, stderr, err := f.ExecCommandCapture(ctx, []string{
			agentCommand, verifyCommand, dir, "--require-delivered", jsonResultFlag, noStatusFlag,
		})
		exit, ok := errors.AsType[*exec.ExitError](err)
		gomega.Expect(ok).To(gomega.BeTrue(), stderr)
		gomega.Expect(exit.ExitCode()).To(gomega.Equal(3), stderr)
		var verdict goal.Verification
		framework.ExpectNoError(json.Unmarshal([]byte(stdout), &verdict))
		gomega.Expect(verdict).To(gomega.Equal(before))
		gomega.Expect(verdict.Matches).To(gomega.BeTrue())
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))

	ginkgo.It("requires intact delivery of the requested commit", func(ctx context.Context) {
		t := ginkgo.GinkgoT()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("DEVSY_HOME", home)
		t.Setenv("DEVSY_CONFIG", "")
		t.Setenv("DEVSY_UI", "")
		t.Setenv("DEVSY_DISABLE_TELEMETRY", "true")
		commit := strings.Repeat("a", 40)
		dir := t.TempDir()
		writeDeliveredEvidence(dir, commit)
		f := framework.NewDefaultFramework("bin")
		args := []string{
			agentCommand,
			verifyCommand,
			dir,
			jsonResultFlag,
			noStatusFlag,
			"--require-commit",
		}
		const intact = `{"id":"review","outcome":"delivered","matches":true,"problems":[]}`
		stdout, stderr, err := f.ExecCommandCapture(ctx, append(args, commit))
		framework.ExpectNoError(err, "devsy agent verify: %s", stderr)
		gomega.Expect(stdout).To(gomega.MatchJSON(intact))

		other := strings.Repeat("b", 40)
		stdout, stderr, err = f.ExecCommandCapture(ctx, append(args, other))
		exit, ok := errors.AsType[*exec.ExitError](err)
		gomega.Expect(ok).To(gomega.BeTrue(), "devsy agent verify: %v (%s)", err, stderr)
		gomega.Expect(exit.ExitCode()).To(gomega.Equal(3), stderr)
		gomega.Expect(stdout).To(gomega.MatchJSON(intact))

		framework.ExpectNoError(os.Remove(filepath.Join(dir, checkFilename)))
		stdout, stderr, err = f.ExecCommandCapture(ctx, append(args, other))
		exit, ok = errors.AsType[*exec.ExitError](err)
		gomega.Expect(ok).To(gomega.BeTrue(), "devsy agent verify: %v (%s)", err, stderr)
		gomega.Expect(exit.ExitCode()).To(gomega.Equal(2), stderr)
		gomega.Expect(stdout).To(gomega.MatchJSON(
			`{"id":"review","outcome":"delivered","matches":false,"problems":["test: evidence check.log is missing"]}`,
		))
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))
})

func writeDeliveredEvidence(dir, commit string) {
	content := []byte("passed\n")
	framework.ExpectNoError(os.WriteFile(filepath.Join(dir, checkFilename), content, 0o600))
	record := goal.Record{
		ID: verificationID, Outcome: goal.OutcomeDelivered, Commit: commit, Attempts: 1,
		Gates: []goal.Gate{
			{
				Name:    "test",
				Attempt: 1,
				Checker: goal.CheckerHost,
				Passed:  true,
				Evidence: []goal.Evidence{
					{Path: checkFilename, SHA256: fmt.Sprintf("%x", sha256.Sum256(content))},
				},
			},
		},
	}
	data, err := json.Marshal(record)
	framework.ExpectNoError(err)
	framework.ExpectNoError(os.WriteFile(filepath.Join(dir, recordFilename), data, 0o600))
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
				verdict := verify(ctx, f, good, 0)
				gomega.Expect(verdict.Matches).To(gomega.BeTrue())
				gomega.Expect(verdict.Problems).To(gomega.Equal([]string{}))
				verifyTamperedCopy(ctx, f, good)

				bad := p.run(
					ctx,
					f,
					"greeting-and-more",
					`sed -i "s/Welcome/Hello there/" src/index.html && sed -i "s/About us/Gone/" src/about.html`,
				)
				gomega.Expect(bad.Outcome).To(gomega.Equal(goal.OutcomeRejected), bad.Reason)
				gomega.Expect(bad.Reason).To(gomega.ContainSubstring("/about.html"))
				verdict = verify(ctx, f, bad, 0)
				gomega.Expect(verdict.Matches).To(gomega.BeTrue())
				gomega.Expect(verdict.Problems).To(gomega.Equal([]string{}))
				refs := p.git(ctx, "for-each-ref", "--format=%(refname)", "refs/heads/goal/")
				gomega.Expect(refs).To(gomega.Equal("refs/heads/goal/greeting"))
			},
		)
	},
)
