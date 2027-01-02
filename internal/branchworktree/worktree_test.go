package branchworktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/git"
	"github.com/stretchr/testify/suite"
)

type WorktreeSuite struct {
	suite.Suite

	repository string
}

func TestWorktreeSuite(t *testing.T) {
	suite.Run(t, new(WorktreeSuite))
}

func (s *WorktreeSuite) SetupTest() {
	t := s.T()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DEVSY_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, name := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+name+"_NAME", "Test")
		t.Setenv("GIT_"+name+"_EMAIL", "test@example.com")
	}
	s.repository = filepath.Join(t.TempDir(), "project")
	s.git(".", "init", "--quiet", "--initial-branch=main", s.repository)
	s.write(s.repository, ".gitignore", "ignored/\n")
	s.write(s.repository, "file", "one")
	s.commit(s.repository, "first")
}

func (s *WorktreeSuite) TestEnsureCreatesOnceAndReuses() {
	first := s.ensure("fix/login")
	s.True(first.Created)
	s.Equal("fix-login", filepath.Base(first.Path))
	s.DirExists(first.Path)

	again := s.ensure("fix/login")
	s.False(again.Created)
	s.True(SameFolder(first.Path, again.Path))
	s.Equal(first.Base, again.Base)
}

func (s *WorktreeSuite) TestEnsureRefusesTheMainFolderAndBadNames() {
	for _, branch := range []string{"main", "-x", "a b", "a..b", "@{-1}"} {
		_, err := Ensure(context.Background(), s.repository, branch)
		s.Error(err, branch)
	}
}

func (s *WorktreeSuite) TestNewBranchIsNotMerged() {
	worktree := s.ensure("idle")
	s.False(s.inspect(worktree).Merged)

	s.write(s.repository, "other", "x")
	s.commit(s.repository, "main moves on")
	s.git(worktree.Path, "merge", "--quiet", "--ff-only", "main")
	s.False(s.inspect(worktree).Merged)
}

func (s *WorktreeSuite) TestNewTaskStaysWhenMainHasMovedAhead() {
	worktree := s.ensure("fresh")
	s.write(s.repository, "other", "x")
	s.commit(s.repository, "main moves on")
	s.False(s.inspect(worktree).Merged)
}

func (s *WorktreeSuite) TestMergedAndCleanThenRemoved() {
	worktree := s.ensure("done")
	s.work(worktree)
	s.False(s.inspect(worktree).Merged)

	s.git(s.repository, "merge", "--quiet", "--no-ff", "-m", "merge", "done")
	s.Equal(State{Merged: true}, s.inspect(worktree))

	s.Require().NoError(Remove(context.Background(), worktree))
	s.NoDirExists(worktree.Path)
	s.git(s.repository, "rev-parse", "--verify", "refs/heads/done")
}

func (s *WorktreeSuite) TestSquashAndRebaseMergesAreProven() {
	squashed := s.ensure("squashed")
	s.work(squashed)
	s.write(s.repository, "other", "x")
	s.commit(s.repository, "main moves on")
	s.False(s.inspect(squashed).Merged)
	s.squash("squashed")
	s.True(s.inspect(squashed).Merged)

	rebased := s.ensure("rebased")
	s.write(rebased.Path, "more", "x")
	s.commit(rebased.Path, "more")
	s.write(s.repository, "another", "x")
	s.commit(s.repository, "main moves on again")
	s.git(s.repository, "cherry-pick", "rebased")
	s.True(s.inspect(rebased).Merged)
}

func (s *WorktreeSuite) TestUnprovableMergesAreKept() {
	for name, change := range map[string]func(Worktree){
		"commits cancel out": func(w Worktree) {
			s.git(w.Path, "revert", "--no-edit", "HEAD")
			s.write(s.repository, "other", "x")
			s.commit(s.repository, "main moves on")
		},
		"reverted": func(Worktree) {
			s.squash("task")
			s.git(s.repository, "revert", "--no-edit", "HEAD")
		},
		"later commit": func(w Worktree) {
			s.squash("task")
			s.write(w.Path, "later", "x")
			s.commit(w.Path, "later")
		},
		"main rewrote it": func(Worktree) {
			s.squash("task")
			s.write(s.repository, "work", "different")
			s.commit(s.repository, "rewrite")
		},
		"merge driver": func(Worktree) {
			s.squash("task")
			s.git(s.repository, "config", "merge.keep.driver", "true")
		},
	} {
		s.Run(name, func() {
			s.SetupTest()
			worktree := s.ensure("task")
			s.work(worktree)
			change(worktree)
			s.False(s.inspect(worktree).Merged)
		})
	}
}

func (s *WorktreeSuite) TestUnfinishedWorkIsKept() {
	for name, change := range map[string]func(Worktree){
		"modified":  func(w Worktree) { s.write(w.Path, "file", "two") },
		"untracked": func(w Worktree) { s.write(w.Path, "new", "x") },
		"staged": func(w Worktree) {
			s.write(w.Path, "new", "x")
			s.git(w.Path, "add", "new")
		},
		"hidden": func(w Worktree) {
			s.git(w.Path, "update-index", "--assume-unchanged", "file")
			s.write(w.Path, "file", "two")
		},
		"replaced link": func(w Worktree) {
			s.Require().NoError(os.Remove(filepath.Join(w.Path, ".git")))
			s.git(w.Path, "init", "--quiet")
		},
		"detached": func(w Worktree) { s.git(w.Path, "switch", "--quiet", "--detach") },
		"locked":   func(w Worktree) { s.git(s.repository, "worktree", "lock", w.Path) },
		"nested": func(w Worktree) {
			s.git(w.Path, "init", "--quiet", "nested")
			s.write(w.Path, "nested/file", "x")
		},
	} {
		s.Run(name, func() {
			s.SetupTest()
			worktree := s.ensure("task")
			s.work(worktree)
			s.git(s.repository, "merge", "--quiet", "--no-ff", "-m", "merge", "task")
			change(worktree)
			s.NotEmpty(s.inspect(worktree).Kept)
		})
	}
}

func (s *WorktreeSuite) TestIgnoredFilesAreReported() {
	worktree := s.ensure("task")
	s.work(worktree)
	s.git(s.repository, "merge", "--quiet", "--no-ff", "-m", "merge", "task")
	s.write(worktree.Path, "ignored/secret", "x")

	state := s.inspect(worktree)
	s.True(state.Merged)
	s.Empty(state.Kept)
	s.Equal("ignored/", state.Ignored)
}

func (s *WorktreeSuite) git(dir string, args ...string) {
	command := exec.Command("git", append([]string{"-C", dir}, args...)...) //nolint:gosec // test
	command.Env = git.WithoutLocationEnv(os.Environ())
	output, err := command.CombinedOutput()
	s.Require().NoError(err, string(output))
}

func (s *WorktreeSuite) write(dir, name, content string) {
	path := filepath.Join(dir, name)
	s.Require().NoError(os.MkdirAll(filepath.Dir(path), 0o750))
	s.Require().NoError(os.WriteFile(path, []byte(content), 0o600))
}

func (s *WorktreeSuite) commit(dir, message string) {
	s.git(dir, "add", "--all")
	s.git(dir, "commit", "--quiet", "-m", message)
}

func (s *WorktreeSuite) ensure(branch string) Worktree {
	worktree, err := Ensure(context.Background(), s.repository, branch)
	s.Require().NoError(err)
	return *worktree
}

func (s *WorktreeSuite) inspect(worktree Worktree) State {
	state, err := Inspect(context.Background(), worktree)
	s.Require().NoError(err)
	return state
}

func (s *WorktreeSuite) work(worktree Worktree) {
	s.write(worktree.Path, "work", "done")
	s.commit(worktree.Path, "work")
}

func (s *WorktreeSuite) squash(branch string) {
	s.git(s.repository, "merge", "--quiet", "--squash", branch)
	s.git(s.repository, "commit", "--quiet", "-m", "squash")
}
