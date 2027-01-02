package up

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/pkg/random"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type linkedWorktreeFixture struct {
	main   string
	first  string
	second string
	common string
}

func linkedGit(ctx context.Context, args ...string) string {
	return strings.TrimSpace(fixtureCommand(ctx, 15*time.Second, []string{
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
	}, append([]string{"git"}, args...)...))
}

func writeLinkedFile(dir, name, content string) {
	//nolint:gosec // Container user must read fixture files.
	framework.ExpectNoError(os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
}

func newLinkedWorktreeFixture(ctx context.Context) linkedWorktreeFixture {
	root := ginkgo.GinkgoT().TempDir()
	f := linkedWorktreeFixture{
		main: filepath.Join(root, "main"), first: filepath.Join(root, "first"),
		second: filepath.Join(root, "second"),
	}
	linkedGit(ctx, "init", "-b", "main", f.main)
	user := "vscode"
	if os.Getuid() == 0 {
		user = microsandboxRootUser
	}
	writeLinkedFile(
		f.main, ".devcontainer.json",
		`{"image":"mcr.microsoft.com/devcontainers/base:ubuntu-24.04","remoteUser":"`+user+`"}`,
	)
	writeLinkedFile(f.main, "staged.txt", "original\n")
	writeLinkedFile(f.main, "unstaged.txt", "original\n")
	linkedGit(ctx, "-C", f.main, "add", ".")
	linkedGit(
		ctx,
		"-C",
		f.main,
		"-c",
		"user.name=Fixture",
		"-c",
		"user.email=fixture@example.invalid",
		"-c",
		"commit.gpgsign=false",
		"commit",
		"-m",
		"initial",
	)
	linkedGit(ctx, "-C", f.main, "worktree", "add", "-b", "first-branch", f.first)
	linkedGit(ctx, "-C", f.main, "worktree", "add", "-b", "second-branch", f.second)
	writeLinkedFile(f.first, "staged.txt", "first staged\n")
	linkedGit(ctx, "-C", f.first, "add", "staged.txt")
	writeLinkedFile(f.first, "unstaged.txt", "first unstaged\n")
	writeLinkedFile(f.second, "staged.txt", "second staged\n")
	linkedGit(ctx, "-C", f.second, "add", "staged.txt")
	writeLinkedFile(f.second, "unstaged.txt", "second unstaged\n")
	f.common = linkedGit(
		ctx,
		"-C",
		f.first,
		"rev-parse",
		"--path-format=absolute",
		"--git-common-dir",
	)
	return f
}

func checkLinkedWorktree(ctx context.Context, f *framework.Framework) {
	linkedWorktreeID := "linked-" + random.String(12)
	fixture := newLinkedWorktreeFixture(ctx)
	gitdir, err := os.ReadFile(filepath.Join(fixture.first, ".git"))
	framework.ExpectNoError(err)
	gomega.Expect(string(gitdir)).
		To(gomega.HavePrefix("gitdir: " + fixture.common + "/worktrees/"))
	mainBefore := linkedGit(ctx, "-C", fixture.main, "status", "--porcelain=v1", "--branch")
	secondBefore := linkedGit(ctx, "-C", fixture.second, "status", "--porcelain=v1", "--branch")
	gomega.Expect(mainBefore).To(gomega.Equal("## main"))
	gomega.Expect(secondBefore).
		To(gomega.Equal("## second-branch\nM  staged.txt\n M unstaged.txt"))

	ginkgo.DeferCleanup(f.DevsyWorkspaceDelete, linkedWorktreeID)
	framework.ExpectNoError(f.DevsyUp(
		ctx,
		fixture.first,
		"--id",
		linkedWorktreeID,
		"--ssh-configure=false",
		"--no-host-credentials",
		"--mount",
		fmt.Sprintf("type=bind,source=%s,target=%s", fixture.common, fixture.common),
	))
	out, err := f.DevsySSH(ctx, linkedWorktreeID,
		"cd /workspaces/"+linkedWorktreeID+
			" && git --no-optional-locks status --porcelain=v1 --branch --untracked-files=no"+
			" && git show :staged.txt && cat unstaged.txt")
	framework.ExpectNoError(err)
	gomega.Expect(strings.TrimSpace(out)).To(gomega.Equal(
		"## first-branch\nM  staged.txt\n M unstaged.txt\nfirst staged\nfirst unstaged"))
	mainAfter := linkedGit(ctx, "-C", fixture.main, "status", "--porcelain=v1", "--branch")
	secondAfter := linkedGit(ctx, "-C", fixture.second, "status", "--porcelain=v1", "--branch")
	gomega.Expect(mainAfter).To(gomega.Equal(mainBefore))
	gomega.Expect(secondAfter).To(gomega.Equal(secondBefore))
	gomega.Expect(linkedGit(ctx, "-C", fixture.second, "show", ":staged.txt")).
		To(gomega.Equal("second staged"))
	secondUnstaged, err := os.ReadFile(filepath.Join(fixture.second, "unstaged.txt"))
	framework.ExpectNoError(err)
	gomega.Expect(string(secondUnstaged)).To(gomega.Equal("second unstaged\n"))
}
