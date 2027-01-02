package up

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/pkg/random"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const worktreeCommit = " && git -c user.name=Fixture -c user.email=fixture@example.invalid" +
	" -c commit.gpgsign=false commit -qm from-container"

const worktreeAttacks = `cd %[1]s
attempt() { if sudo sh -c "$1" >/dev/null 2>&1; then echo "allowed: $1"; fi; }
attempt 'echo x >>%[2]s/config'
attempt 'echo x >%[2]s/hooks/post-commit'
attempt 'echo /tmp >%[2]s/commondir'
attempt 'echo x >%[2]s/config.worktree'
attempt 'echo /tmp >%[3]s/commondir'
attempt 'echo x >%[3]s/config.worktree'
attempt 'echo x >%[3]s/gitdir'
attempt 'mv %[3]s %[3]s.old'
attempt 'mv %[2]s/worktrees %[2]s/moved'
attempt 'rm %[3]s/commondir'
attempt 'echo gitdir: /tmp >.git'
attempt 'mkdir %[3]s/modules/planted'
attempt 'mv %[3]s/modules %[3]s/moved'
attempt 'git config --file %[2]s/config core.hooksPath /tmp'
attempt 'git config core.fsmonitor /bin/true'
sudo git -c safe.directory='*' worktree prune >/dev/null 2>&1
echo done`

func readFixture(file string) string {
	content, err := os.ReadFile(filepath.Clean(file))
	framework.ExpectNoError(err)
	return string(content)
}

func checkAutomaticWorktree(ctx context.Context, f *framework.Framework) {
	workspaceID := "worktree-" + random.String(12)
	fixture := newLinkedWorktreeFixture(ctx)
	gitDir := filepath.Join(fixture.common, "worktrees", "first")
	config := readFixture(filepath.Join(fixture.common, "config"))

	ginkgo.DeferCleanup(f.DevsyWorkspaceDelete, workspaceID)
	framework.ExpectNoError(f.DevsyUp(
		ctx, fixture.first,
		"--id", workspaceID, "--ssh-configure=false", "--no-host-credentials",
	))

	folder := "/workspaces/" + workspaceID
	out, err := f.DevsySSH(ctx, workspaceID,
		"cd "+folder+" && git add unstaged.txt"+worktreeCommit+
			" && git status --porcelain --untracked-files=no && echo ok")
	framework.ExpectNoError(err)
	gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("ok"))
	gomega.Expect(linkedGit(ctx, "-C", fixture.first, "log", "-1", "--format=%s")).
		To(gomega.Equal("from-container"))

	attacks := fmt.Sprintf(worktreeAttacks, folder, fixture.common, gitDir)
	out, err = f.DevsySSH(ctx, workspaceID, attacks)
	framework.ExpectNoError(err)
	gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("done"))

	gomega.Expect(readFixture(filepath.Join(fixture.common, "config"))).To(gomega.Equal(config))
	gomega.Expect(filepath.Join(fixture.common, "commondir")).NotTo(gomega.BeAnExistingFile())
	gomega.Expect(filepath.Join(fixture.common, "hooks", "post-commit")).
		NotTo(gomega.BeAnExistingFile())
	gomega.Expect(linkedGit(ctx, "-C", fixture.main, "worktree", "list")).
		To(gomega.ContainSubstring(fixture.second))

	framework.ExpectNoError(f.DevsyWorkspaceDelete(ctx, workspaceID))
	gomega.Expect(linkedGit(ctx, "-C", fixture.main, "log", "-1", "--format=%s", "first-branch")).
		To(gomega.Equal("from-container"))
	linkedGit(ctx, "-C", fixture.first, "checkout", "--", ".")
	linkedGit(ctx, "-C", fixture.main, "worktree", "remove", fixture.first)
}

const worktreeFullAccess = `cd %[1]s
git commit -qam full 2>&1 && git branch spare && git branch -d spare >/dev/null && echo clean
attempt() { if sudo sh -c "$1" >/dev/null 2>&1; then echo "allowed: $1"; fi; }
attempt 'echo x >>%[2]s/config'
attempt 'echo x >%[2]s/hooks/post-commit'
sudo git -c safe.directory='*' worktree prune >/dev/null 2>&1
true`

func checkFullAccessWorktree(ctx context.Context, f *framework.Framework) {
	workspaceID := "worktree-" + random.String(12)
	fixture := newLinkedWorktreeFixture(ctx)
	linkedGit(ctx, "-C", fixture.main, "config", "user.name", "Fixture")
	linkedGit(ctx, "-C", fixture.main, "config", "user.email", "fixture@example.invalid")
	linkedGit(ctx, "-C", fixture.main, "config", "commit.gpgsign", "false")

	ginkgo.DeferCleanup(f.DevsyWorkspaceDelete, workspaceID)
	framework.ExpectNoError(f.DevsyUp(
		ctx, fixture.first, "--id", workspaceID, "--git-worktree-access", "full",
		"--ssh-configure=false", "--no-host-credentials",
	))

	out, err := f.DevsySSH(ctx, workspaceID,
		fmt.Sprintf(worktreeFullAccess, "/workspaces/"+workspaceID, fixture.common))
	framework.ExpectNoError(err)
	gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal("clean"))
	gomega.Expect(linkedGit(ctx, "-C", fixture.main, "worktree", "list")).
		To(gomega.ContainSubstring(fixture.second))
}
