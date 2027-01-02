package branchworktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/git"
	"github.com/devsy-org/devsy/internal/trust"
)

const (
	headsPrefix  = "refs/heads/"
	originPrefix = "refs/remotes/origin/"
	folderSuffix = ".worktrees"
	gitlinkMode  = "160000 "
	maxExamples  = 3
)

type Worktree struct {
	Repository string
	Path       string
	Branch     string
	Base       string
	Created    bool
}

type entry struct {
	path   string
	branch string
	locked bool
}

func run(ctx context.Context, dir string, args ...string) (string, error) {
	full := append([]string{
		"-C", dir,
		"-c", "core.fsmonitor=false",
		"-c", "core.untrackedCache=false",
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "core.quotePath=false",
	}, args...)
	command := exec.CommandContext(ctx, "git", full...) //nolint:gosec // fixed binary
	command.Env = git.WithoutLocationEnv(os.Environ())
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return "", fmt.Errorf("git %s: %s: %w", strings.Join(args, " "), detail, err)
	}
	return strings.TrimRight(stdout.String(), "\n"), nil
}

func list(ctx context.Context, dir string) ([]entry, error) {
	output, err := run(ctx, dir, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	entries, err := parse(output)
	if err == nil && len(entries) == 0 {
		err = fmt.Errorf("%s is not a Git repository", dir)
	}
	return entries, err
}

func parse(output string) ([]entry, error) {
	var entries []entry
	for field := range strings.SplitSeq(output, "\x00") {
		key, value, _ := strings.Cut(field, " ")
		if key == "worktree" {
			entries = append(entries, entry{path: value})
			continue
		}
		if len(entries) == 0 {
			continue
		}
		if key == "bare" {
			return nil, errors.New("a bare repository has no main folder to make worktrees beside")
		}
		entries[len(entries)-1].set(key, value)
	}
	return entries, nil
}

func (e *entry) set(key, value string) {
	switch key {
	case "branch":
		e.branch = value
	case "locked":
		e.locked = true
	}
}

func resolve(ctx context.Context, dir, revision string) (string, error) {
	return run(ctx, dir, "rev-parse", "--verify", "--quiet", "--end-of-options", revision)
}

func Ensure(ctx context.Context, dir, branch string) (*Worktree, error) {
	if err := checkName(ctx, dir, branch); err != nil {
		return nil, err
	}
	result, err := locate(ctx, dir, branch)
	if err != nil {
		return nil, err
	}
	if result.Created {
		result.Base, err = add(ctx, dir, result)
	} else {
		result.Base, err = base(ctx, dir, branch)
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

func checkName(ctx context.Context, dir, branch string) error {
	_, err := run(ctx, dir, "check-ref-format", "--branch", branch)
	if err != nil || strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "@") {
		return fmt.Errorf("%q is not a branch name", branch)
	}
	return nil
}

func locate(ctx context.Context, dir, branch string) (*Worktree, error) {
	entries, err := list(ctx, dir)
	if err != nil {
		return nil, err
	}
	result := &Worktree{Repository: entries[0].path, Branch: branch}
	index := slices.IndexFunc(entries, func(e entry) bool { return e.branch == headsPrefix+branch })
	switch {
	case index == 0:
		return nil, fmt.Errorf(
			"branch %s is checked out in %s, switch that folder to another branch first",
			branch, entries[0].path)
	case index > 0:
		result.Path = entries[index].path
	default:
		result.Path = filepath.Join(
			entries[0].path+folderSuffix, strings.ReplaceAll(branch, "/", "-"))
		result.Created = true
	}
	return result, nil
}

func add(ctx context.Context, dir string, worktree *Worktree) (string, error) {
	branch := worktree.Branch
	args := []string{"worktree", "add", "--quiet"}
	existing := true
	switch {
	case exists(ctx, dir, headsPrefix+branch):
		args = append(args, worktree.Path, branch)
	case exists(ctx, dir, originPrefix+branch):
		args = append(args, "--track", "-b", branch, worktree.Path, "origin/"+branch)
	default:
		args = append(args, "-b", branch, worktree.Path, "HEAD")
		existing = false
	}
	if _, err := run(ctx, dir, args...); err != nil {
		return "", err
	}
	if existing {
		return base(ctx, dir, branch)
	}
	return resolve(ctx, dir, headsPrefix+branch)
}

func exists(ctx context.Context, dir, ref string) bool {
	_, err := resolve(ctx, dir, ref)
	return err == nil
}

func base(ctx context.Context, dir, branch string) (string, error) {
	tip, err := resolve(ctx, dir, headsPrefix+branch)
	if err != nil {
		return "", err
	}
	for _, target := range targets(ctx, dir) {
		if common, err := run(ctx, dir, "merge-base", tip, target); err == nil {
			return common, nil
		}
	}
	return tip, nil
}

func targets(ctx context.Context, dir string) []string {
	names := []string{"main", "master"}
	if ref, err := run(ctx, dir, "symbolic-ref", "--quiet", originPrefix+"HEAD"); err == nil {
		names = []string{strings.TrimPrefix(ref, originPrefix)}
	}
	var found []string
	for _, name := range names {
		for _, ref := range []string{originPrefix + name, headsPrefix + name} {
			if exists(ctx, dir, ref) {
				found = append(found, ref)
			}
		}
	}
	return found
}

type State struct {
	Merged  bool
	Kept    string
	Ignored string
}

func Inspect(ctx context.Context, worktree Worktree) (State, error) {
	if !exists(ctx, worktree.Repository, headsPrefix+worktree.Branch) {
		return State{Kept: "the branch no longer exists, so its state is unknown"}, nil
	}
	tip, err := resolve(ctx, worktree.Repository, headsPrefix+worktree.Branch)
	if err != nil {
		return State{}, err
	}
	merged, reason := mergedInto(ctx, worktree, tip)
	if !merged {
		return State{Kept: reason}, nil
	}
	state, err := inspectFolder(ctx, worktree, tip)
	state.Merged = true
	return state, err
}

func mergedInto(ctx context.Context, worktree Worktree, tip string) (merged bool, reason string) {
	if tip == worktree.Base || !committedOn(ctx, worktree) {
		return false, "Git records no commit made on it here"
	}
	found := slices.DeleteFunc(targets(ctx, worktree.Repository), func(target string) bool {
		return strings.HasSuffix(target, "/"+worktree.Branch)
	})
	for _, target := range found {
		if contains(ctx, worktree.Repository, target, tip) {
			return true, ""
		}
	}
	return false, "its changes are not provably all in the default branch"
}

func contains(ctx context.Context, repository, target, tip string) bool {
	if _, err := run(ctx, repository, "merge-base", "--is-ancestor", tip, target); err == nil {
		return true
	}
	if drivers, _ := run(
		ctx, repository, "config", "--get-regexp", `^merge\..*\.driver$`,
	); drivers != "" {
		return false
	}
	if !changesSomething(ctx, repository, target, tip) {
		return false
	}
	merged, err := run(ctx, repository, "merge-tree", "--write-tree", target, tip)
	if err != nil {
		return false
	}
	current, err := resolve(ctx, repository, target+"^{tree}")
	return err == nil && merged == current
}

func changesSomething(ctx context.Context, repository, target, tip string) bool {
	fork, err := run(ctx, repository, "merge-base", target, tip)
	if err != nil {
		return false
	}
	_, err = run(ctx, repository, "diff", "--quiet", "--no-ext-diff", fork, tip)
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}

func committedOn(ctx context.Context, worktree Worktree) bool {
	output, err := run(ctx, worktree.Repository,
		"log", "--walk-reflogs", "--format=%gs", headsPrefix+worktree.Branch, "--")
	if err != nil {
		return false
	}
	return slices.ContainsFunc(strings.Split(output, "\n"), func(line string) bool {
		return strings.HasPrefix(line, "commit")
	})
}

func inspectFolder(ctx context.Context, worktree Worktree, tip string) (State, error) {
	entries, err := list(ctx, worktree.Repository)
	if err != nil {
		return State{}, err
	}
	if reason := registration(entries, worktree); reason != "" {
		return State{Kept: reason}, nil
	}
	folder, reason, err := folderAt(ctx, worktree, tip)
	if err != nil || reason != "" {
		return State{Kept: reason}, err
	}
	for _, check := range []func(context.Context) (string, error){
		folder.inProgress, folder.hiddenFiles, folder.submodules,
	} {
		if reason, err := check(ctx); err != nil || reason != "" {
			return State{Kept: reason}, err
		}
	}
	return folder.changes(ctx)
}

func folderAt(ctx context.Context, worktree Worktree, tip string) (folder, string, error) {
	found, err := openFolder(ctx, worktree)
	if err != nil || found.gitDir == "" {
		return found, "the folder's link to the repository was changed", err
	}
	head, err := found.run(ctx, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return found, "", err
	}
	if head != tip {
		return found, "the folder is not at the tip of the branch", nil
	}
	return found, "", nil
}

type folder struct {
	path   string
	gitDir string
}

func openFolder(ctx context.Context, worktree Worktree) (folder, error) {
	common, err := run(ctx, worktree.Repository,
		"rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return folder{}, err
	}
	pointer := filepath.Join(worktree.Path, ".git")
	gitDir, ok := readPath(pointer, "gitdir: ")
	if !ok || !samePath(filepath.Dir(gitDir), filepath.Join(common, "worktrees")) {
		return folder{}, nil
	}
	back, ok := readPath(filepath.Join(gitDir, "gitdir"), "")
	if !ok || !samePath(back, pointer) {
		return folder{}, nil
	}
	return folder{path: worktree.Path, gitDir: gitDir}, nil
}

func readPath(file, prefix string) (string, bool) {
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	content, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return "", false
	}
	value, found := strings.CutPrefix(strings.TrimRight(string(content), "\r\n"), prefix)
	if !found || value == "" {
		return "", false
	}
	if !filepath.IsAbs(value) {
		value = filepath.Join(filepath.Dir(file), value)
	}
	return value, true
}

func (f folder) run(ctx context.Context, args ...string) (string, error) {
	return run(
		ctx,
		f.path,
		append([]string{"--git-dir=" + f.gitDir, "--work-tree=" + f.path}, args...)...)
}

func registration(entries []entry, worktree Worktree) string {
	index := slices.IndexFunc(
		entries,
		func(e entry) bool { return samePath(e.path, worktree.Path) },
	)
	switch {
	case index <= 0:
		return "the worktree folder is missing or is no longer a worktree"
	case entries[index].locked:
		return "the worktree is locked"
	case entries[index].branch != headsPrefix+worktree.Branch:
		return "the folder is on another branch or in the middle of a rebase"
	}
	return ""
}

func (f folder) inProgress(context.Context) (string, error) {
	for _, name := range []string{
		"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG", "rebase-merge", "rebase-apply",
	} {
		if _, err := os.Lstat(filepath.Join(f.gitDir, name)); err == nil {
			return "a merge, rebase or similar is unfinished (" + name + ")", nil
		}
	}
	return "", nil
}

func (f folder) hiddenFiles(ctx context.Context) (string, error) {
	flagged, err := f.run(ctx, "ls-files", "-v", "-z")
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(strings.Split(flagged, "\x00"), func(field string) bool {
		return field != "" && (field[0] == 'S' || field[0] >= 'a' && field[0] <= 'z')
	}) {
		return "some files are marked to be skipped by Git, so changes may be hidden", nil
	}
	return "", nil
}

func (f folder) submodules(ctx context.Context) (string, error) {
	staged, err := f.run(ctx, "ls-files", "--stage", "-z")
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(strings.Split(staged, "\x00"), func(field string) bool {
		return strings.HasPrefix(field, gitlinkMode)
	}) {
		return "it has submodules, which Devsy does not check", nil
	}
	return "", nil
}

func (f folder) changes(ctx context.Context) (State, error) {
	output, err := f.run(ctx, "status", "--porcelain", "-z", "--no-renames",
		"--untracked-files=normal", "--ignored=traditional", "--ignore-submodules=all")
	if err != nil {
		return State{}, err
	}
	var dirty, ignored []string
	for field := range strings.SplitSeq(output, "\x00") {
		if name, found := strings.CutPrefix(field, "!! "); found {
			ignored = append(ignored, name)
		} else if field != "" {
			dirty = append(dirty, field[3:])
		}
	}
	state := State{Ignored: examples(ignored)}
	if len(dirty) > 0 {
		state.Kept = "it has uncommitted changes (" + examples(dirty) + ")"
	}
	return state, nil
}

func examples(names []string) string {
	if len(names) > maxExamples {
		return strings.Join(names[:maxExamples], ", ") + ", ..."
	}
	return strings.Join(names, ", ")
}

func samePath(a, b string) bool {
	first, err := os.Stat(a)
	if err != nil {
		return false
	}
	second, err := os.Stat(b)
	return err == nil && os.SameFile(first, second)
}

func SameFolder(a, b string) bool {
	return samePath(a, b)
}

func Remove(ctx context.Context, worktree Worktree) error {
	key := trust.KeyFor(worktree.Path)
	_, err := run(ctx, worktree.Repository, "worktree", "remove", worktree.Path)
	if err != nil {
		return err
	}
	_ = os.Remove(worktree.Repository + folderSuffix)
	store, err := trust.Open()
	if err != nil {
		return err
	}
	_, err = store.Remove(key)
	return err
}
