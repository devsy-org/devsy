package up

import (
	"context"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/pkg/random"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const cmdStop = "stop"

func checkBranchWorktree(ctx context.Context, f *framework.Framework) {
	fixture := newLinkedWorktreeFixture(ctx)
	branch := "task-" + random.String(8)
	workspaceID := "main-" + branch
	folder := filepath.Join(fixture.main+".worktrees", branch)

	ginkgo.DeferCleanup(f.DevsyWorkspaceDelete, workspaceID)
	options := []string{"--ssh-configure=false", "--no-host-credentials"}
	up := append([]string{fixture.main, "--branch", branch}, options...)
	framework.ExpectNoError(f.DevsyUp(ctx, up...))
	framework.ExpectNoError(f.DevsyUp(ctx, up...))

	_, err := f.DevsySSH(ctx, workspaceID, "cd /workspaces/"+workspaceID+
		" && echo done >work && git add work"+worktreeCommit)
	framework.ExpectNoError(err)

	prune := []string{cmdWorkspace, "prune", "--merged", resultFormatFlag, "json", workspaceID}
	out, _, err := f.ExecCommandCapture(ctx, prune)
	framework.ExpectNoError(err)
	gomega.Expect(out).To(gomega.ContainSubstring(`"result":"kept"`))

	linkedGit(ctx, "-C", fixture.main, "-c", "user.name=Fixture",
		"-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false",
		"merge", "--no-ff", "-m", "merge", branch)
	writeLinkedFile(folder, "unsaved", "x\n")
	out, _, err = f.ExecCommandCapture(ctx, prune)
	framework.ExpectNoError(err)
	gomega.Expect(out).To(gomega.ContainSubstring("uncommitted changes"))
	gomega.Expect(folder).To(gomega.BeADirectory())

	framework.ExpectNoError(os.Remove(filepath.Join(folder, "unsaved")))
	_, _, err = f.ExecCommandCapture(ctx, []string{cmdWorkspace, cmdStop, workspaceID})
	framework.ExpectNoError(err)
	next := "next-" + random.String(8)
	ginkgo.DeferCleanup(f.DevsyWorkspaceDelete, "main-"+next)
	framework.ExpectNoError(
		f.DevsyUp(ctx, append([]string{fixture.main, "--branch", next}, options...)...),
	)
	gomega.Expect(folder).NotTo(gomega.BeADirectory())
	listed, err := f.DevsyList(ctx)
	framework.ExpectNoError(err)
	gomega.Expect(listed).NotTo(gomega.ContainSubstring(workspaceID))
	linkedGit(ctx, "-C", fixture.main, "rev-parse", "--verify", "refs/heads/"+branch)
}
