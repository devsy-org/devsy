package goal

import (
	"context"
	"encoding/json"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/goal"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.It(
	"reports a shallow clone when exporting a private bundle",
	ginkgo.Label("goal"),
	func(ctx context.Context) {
		t := ginkgo.GinkgoT()
		t.Setenv("DEVSY_HOME", t.TempDir())
		p := newProject(ctx)
		commit := p.git(ctx, "rev-parse", "HEAD")
		p.write(".git/shallow", commit+"\n")
		file := filepath.Join(t.TempDir(), "new.bundle")
		_, stderr, err := framework.NewDefaultFramework("bin").ExecCommandCapture(ctx, []string{
			agentCommand,
			"bundle",
			p.dir,
			"delivery",
			"--require-commit=" + commit,
			"--output",
			file,
			jsonResultFlag,
			noStatusFlag,
		})
		gomega.Expect(err).To(gomega.HaveOccurred())
		var problem struct {
			Code string `json:"code"`
		}
		framework.ExpectNoError(json.Unmarshal([]byte(stderr), &problem), stderr)
		gomega.Expect(problem.Code).To(gomega.Equal("bundle_shallow_clone"))
		gomega.Expect(file).NotTo(gomega.BeAnExistingFile())
	},
)

func verifyOfflineBundle(
	ctx context.Context,
	f *framework.Framework,
	p project,
	record goal.Record,
) {
	t := ginkgo.GinkgoT()
	file := filepath.Join(t.TempDir(), "offline.bundle")
	out, stderr, err := f.ExecCommandCapture(ctx, []string{
		agentCommand, "bundle", p.dir, record.ID,
		"--require-commit=" + record.Commit, "--output", file, jsonResultFlag,
	})
	framework.ExpectNoError(err, stderr)
	var bundle goal.DeliveryBundle
	framework.ExpectNoError(json.Unmarshal([]byte(out), &bundle))
	gomega.Expect(bundle.Commit).To(gomega.Equal(record.Commit))
	received := project{dir: t.TempDir()}
	received.git(ctx, "init", "--bare", "-q")
	branch := "refs/heads/" + record.Branch
	ref := record.EvidenceRef
	received.git(ctx, "fetch", "--no-tags", file, branch+":"+branch, ref+":"+ref)
	gomega.Expect(received.git(ctx, "rev-parse", branch)).To(gomega.Equal(record.Commit))
	gomega.Expect(received.git(ctx, "rev-parse", ref)).To(gomega.Equal(bundle.EvidenceCommit))
	verdict, err := f.ExecCommandJSON(ctx, []string{
		agentCommand, verifyCommand, received.dir, "--from-git=" + record.ID,
		"--require-commit=" + record.Commit, jsonResultFlag,
	})
	framework.ExpectNoError(err)
	gomega.Expect(verdict["matches"]).To(gomega.BeTrue())
}
