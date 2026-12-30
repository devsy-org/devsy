package compare

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/devsy-org/devsy/internal/batch"
)

func git(ctx context.Context, dir string, args ...string) error {
	return batch.Git(ctx, batch.GitCall{Dir: dir}, args...)
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	return batch.GitOutput(ctx, batch.GitCall{Dir: dir}, args...)
}

func ResolveSource(ctx context.Context, path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", path, err)
	}
	top, err := gitOutput(ctx, abs, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("%s is not a git repository with a working folder: %w", abs, err)
	}
	if _, err := gitOutput(ctx, top, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		return "", fmt.Errorf("%s has no commit yet: commit something first", top)
	}
	return top, nil
}

func identity(ctx context.Context, source string) []string {
	var env []string
	name, _ := gitOutput(ctx, source, "config", "user.name")
	email, _ := gitOutput(ctx, source, "config", "user.email")
	if name != "" {
		env = append(env, "GIT_AUTHOR_NAME="+name, "GIT_COMMITTER_NAME="+name)
	}
	if email != "" {
		env = append(env, "GIT_AUTHOR_EMAIL="+email, "GIT_COMMITTER_EMAIL="+email)
	}
	return env
}

func requireIdentity(ctx context.Context, source, repository string) error {
	call := batch.GitCall{Dir: repository, Env: identity(ctx, source)}
	for _, variable := range []string{"GIT_AUTHOR_IDENT", "GIT_COMMITTER_IDENT"} {
		if _, err := batch.GitOutput(ctx, call, "var", variable); err != nil {
			return fmt.Errorf("git does not know who you are, and a commit needs that. " +
				"Set it with 'git config --global user.name \"Your Name\"' and " +
				"'git config --global user.email you@example.com', then try again")
		}
	}
	return nil
}

func (r *Runner) prepareSource(ctx context.Context, c *Comparison) error {
	bare := r.Store.source(c.Name)
	if err := os.RemoveAll(bare); err != nil {
		return fmt.Errorf("remove an unfinished copy: %w", err)
	}
	source := c.Options.Source
	if err := git(ctx, "", "clone", "--quiet", "--bare", "--", source, bare); err != nil {
		return err
	}
	head, err := gitOutput(ctx, bare, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("%s has no commit yet: %w", source, err)
	}
	branch, _ := gitOutput(ctx, bare, "symbolic-ref", "--short", "HEAD")
	base, warning, err := startingPoint(ctx, c, bare, head)
	if err != nil {
		return err
	}
	c.Head, c.Base, c.BaseBranch, c.Warning = head, base, branch, warning
	return nil
}

func startingPoint(
	ctx context.Context, c *Comparison, bare, head string,
) (base, warning string, err error) {
	source := c.Options.Source
	dirty, err := batch.GitOutput(ctx,
		batch.GitCall{Dir: source, Env: []string{"GIT_OPTIONAL_LOCKS=0"}},
		"status", "--porcelain")
	switch {
	case err != nil:
		return "", "", err
	case dirty == "":
		return head, "", nil
	case c.Options.IncludeUncommitted:
		base, err = snapshotWorkingTree(ctx, c, bare, head)
		return base, "", err
	default:
		return head, "uncommitted changes in " + source +
			" are not included: agents start from the last commit", nil
	}
}

func snapshotWorkingTree(ctx context.Context, c *Comparison, bare, head string) (string, error) {
	if err := requireIdentity(ctx, c.Options.Source, bare); err != nil {
		return "", err
	}
	index := filepath.Join(filepath.Dir(bare), "source.index")
	defer func() { _ = os.Remove(index) }()
	env := append(identity(ctx, c.Options.Source),
		"GIT_INDEX_FILE="+index, "GIT_OPTIONAL_LOCKS=0")
	call := batch.GitCall{Dir: c.Options.Source, Env: env}
	if err := copyExcludes(ctx, c.Options.Source, bare); err != nil {
		return "", err
	}
	prefix := append(sourceSettings(ctx, c.Options.Source, "core.excludesFile", "core.autocrlf"),
		"--git-dir="+bare, "--work-tree="+c.Options.Source)
	run := func(args ...string) (string, error) {
		return batch.GitOutput(ctx, call, append(append([]string{}, prefix...), args...)...)
	}
	if _, err := run("read-tree", head); err != nil {
		return "", err
	}
	if _, err := run("add", "-A"); err != nil {
		return "", fmt.Errorf("record uncommitted changes: %w", err)
	}
	tree, err := run("write-tree")
	if err != nil {
		return "", err
	}
	message := "Uncommitted work when devsy agent compare " + c.Name + " started"
	return batch.GitOutput(ctx, batch.GitCall{Dir: bare, Env: env},
		"commit-tree", tree, "-p", head, "-m", message)
}

func sourceSettings(ctx context.Context, source string, keys ...string) []string {
	var args []string
	for _, key := range keys {
		value, err := gitOutput(ctx, source, "config", "--get", key)
		if err == nil {
			args = append(args, "-c", key+"="+value)
		}
	}
	return args
}

func copyExcludes(ctx context.Context, source, bare string) error {
	path, err := gitOutput(ctx, source, "rev-parse", "--git-path", "info/exclude")
	if err != nil {
		return err
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(source, path)
	}
	data, err := os.ReadFile(path) //nolint:gosec // the path git reports for this repository
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the repository's exclude list: %w", err)
	}
	info := filepath.Join(bare, "info")
	if err := os.MkdirAll(info, batch.DirPerm); err != nil {
		return fmt.Errorf("copy the exclude list: %w", err)
	}
	//nolint:gosec // bare is the copy this run made
	if err := os.WriteFile(filepath.Join(info, "exclude"), data, batch.FilePerm); err != nil {
		return fmt.Errorf("copy the exclude list: %w", err)
	}
	return nil
}

func (r *Runner) checkout(ctx context.Context, c *Comparison, p paths) error {
	bare := r.Store.source(c.Name)
	if err := git(
		ctx,
		"",
		"clone",
		"--quiet",
		"--no-hardlinks",
		"--",
		bare,
		p.checkout,
	); err != nil {
		return err
	}
	if err := git(ctx, p.checkout, "checkout", "--quiet", "--detach", c.Base); err != nil {
		return err
	}
	return git(ctx, p.checkout, "remote", "remove", "origin")
}

func (r *Runner) applyPatch(ctx context.Context, c *Comparison, cand *Candidate, p paths) error {
	bare := r.Store.source(c.Name)
	index := p.patch + ".index"
	defer func() { _ = os.Remove(index) }()
	call := batch.GitCall{Dir: bare, Env: []string{"GIT_INDEX_FILE=" + index}}
	if err := batch.Git(ctx, call, "read-tree", c.Base); err != nil {
		return err
	}
	err := batch.Git(ctx, call, "apply", "--cached", "--binary", "--whitespace=nowarn", p.patch)
	if err != nil {
		return err
	}
	tree, err := batch.GitOutput(ctx, call, "write-tree")
	if err != nil {
		return err
	}
	out, err := gitOutput(ctx, bare, "diff", "--numstat", "--no-renames", c.Base, tree)
	if err != nil {
		return err
	}
	cand.Tree, cand.Files, cand.Insertions, cand.Deletions = tree, 0, 0, 0
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 {
			continue
		}
		added, _ := strconv.Atoi(fields[0])
		removed, _ := strconv.Atoi(fields[1])
		cand.Files++
		cand.Insertions += added
		cand.Deletions += removed
	}
	return nil
}

func (s Store) Diff(ctx context.Context, c *Comparison, cand, other *Candidate) (string, error) {
	from, to := c.Base, cand.Tree
	if other != nil {
		from, to = cand.Tree, other.Tree
		if from == "" {
			from = c.Base
		}
		if to == "" {
			to = c.Base
		}
	}
	if to == "" {
		return "", nil
	}
	return gitOutput(ctx, s.source(c.Name),
		"diff", "--stat", "--patch", "--no-color", "--no-ext-diff", "--no-textconv",
		"--ignore-submodules=none", "--submodule=short", from, to)
}

type KeepRequest struct {
	Branch  string
	Message string
}

func (s Store) Keep(ctx context.Context, c *Comparison, cand *Candidate, req KeepRequest) error {
	if err := c.keepable(cand); err != nil {
		return err
	}
	source, bare := c.Options.Source, s.source(c.Name)
	if _, err := gitOutput(ctx, source, "rev-parse", "--git-dir"); err != nil {
		return fmt.Errorf("the repository %s is no longer there or is not a git repository; "+
			"the change is still saved, see 'devsy agent compare diff %s %s'", source, c.Name, cand.ID)
	}
	if err := requireIdentity(ctx, source, bare); err != nil {
		return err
	}
	branch, err := newBranch(ctx, source, req.Branch, "compare/"+c.Name+"-"+cand.ID)
	if err != nil {
		return err
	}
	commit, err := s.commitCandidate(ctx, c, cand, req.Message)
	if err != nil {
		return err
	}
	kept := "refs/kept/" + cand.ID
	if err := git(ctx, bare, "update-ref", kept, commit); err != nil {
		return err
	}
	err = batch.Git(ctx, batch.GitCall{Dir: source, Env: []string{"GIT_OPTIONAL_LOCKS=0"}},
		"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules",
		"--", bare, kept+":refs/heads/"+branch)
	if err != nil {
		return fmt.Errorf("create branch %s: %w", branch, err)
	}
	cand.Branch = branch
	return s.Save(c)
}

func (c *Comparison) keepable(cand *Candidate) error {
	if cand.Unsaved {
		return fmt.Errorf("the change of candidate %s is not saved yet: run "+
			"'devsy agent compare run %s' first", cand.ID, c.Name)
	}
	if cand.Tree == "" || cand.Files == 0 {
		return fmt.Errorf("candidate %s has no saved change to keep", cand.ID)
	}
	return nil
}

func newBranch(ctx context.Context, source, asked, fallback string) (string, error) {
	branch := asked
	if branch == "" {
		branch = fallback
	}
	if _, err := gitOutput(ctx, source, "check-ref-format", "--branch", branch); err != nil {
		return "", fmt.Errorf("invalid branch name %q", branch)
	}
	_, err := gitOutput(ctx, source, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err == nil {
		return "", fmt.Errorf(
			"branch %s already exists in %s: choose another with --branch", branch, source)
	}
	return branch, nil
}

func (s Store) commitCandidate(
	ctx context.Context, c *Comparison, cand *Candidate, message string,
) (string, error) {
	source, bare := c.Options.Source, s.source(c.Name)
	if message == "" {
		message = firstLine(c.Options.Task, 72) + "\n\nCandidate " + cand.ID +
			" of devsy agent compare " + c.Name + ".\n\nTask:\n" + c.Options.Task
	}
	args := sourceSettings(ctx, source,
		"user.signingKey", "gpg.format", "gpg.program", "gpg.ssh.program")
	args = append(args, "commit-tree", cand.Tree, "-p", c.Base, "-m", message)
	if sign, _ := gitOutput(ctx, source, "config", "--bool", "commit.gpgsign"); sign == "true" {
		args = append(args, "-S")
	}
	return batch.GitOutput(ctx, batch.GitCall{Dir: bare, Env: identity(ctx, source)}, args...)
}

func firstLine(text string, limit int) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(shorten(line, limit))
}
