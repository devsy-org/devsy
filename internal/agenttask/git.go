package agenttask

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const refPrefix = "refs/devsy/agent-tasks/"

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

type repo struct {
	dir string
}

func (r repo) run(ctx context.Context, env []string, stdout io.Writer, args ...string) error {
	//nolint:gosec // G204, G702: a fixed program with arguments this package builds
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = r.dir
	cmd.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = stdout, &stderr
	if err := cmd.Run(); err != nil {
		text := strings.TrimSpace(stderr.String())
		if text == "" {
			text = err.Error()
		}
		return fmt.Errorf("git %s: %s", args[0], text)
	}
	return nil
}

func (r repo) output(ctx context.Context, env []string, args ...string) (string, error) {
	var out bytes.Buffer
	if err := r.run(ctx, env, &out, args...); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

func (r repo) gitDir(ctx context.Context) (string, error) {
	return r.output(ctx, nil, "rev-parse", "--absolute-git-dir")
}

func (r repo) head(ctx context.Context) string {
	head, err := r.output(ctx, nil, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		return ""
	}
	return head
}

func (r repo) snapshot(ctx context.Context, scratch string) (string, error) {
	index := filepath.Join(scratch, "snapshot-index")
	defer func() { _ = os.Remove(index) }()
	if current, err := r.output(ctx, nil, "rev-parse", "--git-path", "index"); err == nil {
		if !filepath.IsAbs(current) {
			current = filepath.Join(r.dir, current)
		}
		_ = copyFile(current, index)
	}
	env := []string{"GIT_INDEX_FILE=" + index}
	if err := r.run(ctx, env, io.Discard, "add", "-A", "."); err != nil {
		return "", err
	}
	return r.output(ctx, env, "write-tree")
}

type change struct {
	files   int
	added   int
	removed int
}

func (r repo) stat(ctx context.Context, before, after string) (change, error) {
	total := change{}
	out, err := r.output(ctx, nil, "diff", "--numstat", before, after)
	if err != nil {
		return total, err
	}
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		total.files++
		if n, convErr := strconv.Atoi(fields[0]); convErr == nil {
			total.added += n
		}
		if n, convErr := strconv.Atoi(fields[1]); convErr == nil {
			total.removed += n
		}
	}
	return total, nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from) // #nosec G304 -- the repository's own index
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, fileMode) // #nosec G304
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	return errors.Join(copyErr, out.Close())
}

func ResolveStore(ctx context.Context, dir string) (Store, error) {
	if root := os.Getenv(RootVariable); root != "" {
		return Store{Root: root, Dir: dir}, nil
	}
	if gitDir, err := (repo{dir: dir}).gitDir(ctx); err == nil {
		return Store{Root: filepath.Join(gitDir, "devsy-agent-tasks"), Dir: dir}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Store{}, fmt.Errorf("find a place for agent tasks: %w", err)
	}
	return Store{Root: filepath.Join(home, ".devsy", "agent-tasks"), Dir: dir}, nil
}

func (s Store) Diff(ctx context.Context, name string, out io.Writer) error {
	return s.diff(ctx, name, out, "diff", "--binary")
}

func (s Store) DiffStat(ctx context.Context, name string, out io.Writer) error {
	return s.diff(ctx, name, out, "diff", "--stat")
}

func (s Store) Discard(ctx context.Context, name string) (*State, error) {
	return s.discard(ctx, name, "")
}

func (s Store) DiscardReviewed(ctx context.Context, name, reviewID string) (*State, error) {
	if strings.TrimSpace(reviewID) == "" {
		return nil, errors.New("a review ID is required for guarded discard")
	}
	if err := ValidName(name); err != nil {
		return nil, err
	}
	return s.discard(ctx, name, reviewID)
}

func (s Store) discard(ctx context.Context, name, reviewID string) (*State, error) {
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	state, err := s.Resolve(name)
	if err != nil {
		return nil, err
	}
	if err := discardable(state); err != nil {
		return state, err
	}
	result := taskSnapshot{state: state}
	if state.Discarded {
		return state, result.checkReview(reviewID)
	}
	result.tree, err = (repo{dir: state.Dir}).snapshot(ctx, s.taskDir(state.Name))
	if err != nil {
		return nil, err
	}
	if err := result.checkReview(reviewID); err != nil {
		return nil, err
	}
	return s.finishDiscard(ctx, result)
}

func (s Store) finishDiscard(ctx context.Context, result taskSnapshot) (*State, error) {
	state := result.state
	r := repo{dir: state.Dir}
	if err := r.keepRef(ctx, state, result.tree); err != nil {
		return nil, err
	}
	if err := r.restore(ctx, result, s.taskDir(state.Name)); err != nil {
		return nil, fmt.Errorf("return the folder to its starting point: %w", err)
	}
	state.Discarded = true
	if state.Status == StatusWaiting {
		withdrawQuestion(state)
	}
	state.Files, state.Added, state.Removed = 0, 0, 0
	return state, s.save(state)
}

func (s Store) diff(ctx context.Context, name string, out io.Writer, args ...string) error {
	state, err := s.Resolve(name)
	if err != nil {
		return err
	}
	if state.BaseTree == "" {
		return errors.New(
			"this task has no recorded starting point: the folder is not a git repository",
		)
	}
	r := repo{dir: state.Dir}
	after, err := r.snapshot(ctx, s.taskDir(state.Name))
	if err != nil {
		return err
	}
	return r.run(ctx, nil, out, append(args, state.BaseTree, after)...)
}

func discardable(state *State) error {
	switch {
	case state.Active():
		return fmt.Errorf("task %s is still running; stop it first", state.Name)
	case state.BaseTree == "":
		return errors.New("this task has no recorded starting point to return to")
	}
	return nil
}

func (r repo) restore(ctx context.Context, result taskSnapshot, scratch string) error {
	index := filepath.Join(scratch, "restore-index")
	defer func() { _ = os.Remove(index) }()
	env := []string{"GIT_INDEX_FILE=" + index}
	state := result.state
	if err := r.run(ctx, env, io.Discard, "read-tree", result.tree); err != nil {
		return err
	}
	if err := r.run(ctx, env, io.Discard, "update-index", "--refresh"); err != nil {
		return errors.Join(errStaleReview, err)
	}
	if err := r.run(
		ctx,
		env,
		io.Discard,
		"read-tree",
		"-m",
		"-u",
		result.tree,
		state.BaseTree,
	); err != nil {
		return errors.Join(errStaleReview, err)
	}
	if state.BaseHead == "" {
		return r.run(ctx, nil, io.Discard, "read-tree", state.BaseTree)
	}
	if r.head(ctx) != state.BaseHead {
		if err := r.run(ctx, nil, io.Discard, "reset", "-q", "--soft", state.BaseHead); err != nil {
			return err
		}
	}
	return r.run(ctx, nil, io.Discard, "reset", "-q")
}

func (s Store) Keep(ctx context.Context, name string, opts KeepOptions) (*State, error) {
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	result, err := s.snapshotForKeep(ctx, name)
	if err != nil {
		return nil, err
	}
	if err := result.checkReview(opts.ReviewID); err != nil {
		return nil, err
	}
	own, err := (repo{dir: result.state.Dir}).ownChanges(ctx, result, s.taskDir(result.state.Name))
	switch {
	case errors.Is(err, errBuildsOnUncommitted) && opts.Branch == "":
	case err != nil:
		return nil, err
	default:
		result.tree = own
	}
	return s.recordResult(ctx, result, opts.Branch)
}

var errBuildsOnUncommitted = errors.New(
	"the agent changed work you had not committed before the task started, " +
		"so a branch would include it; the changes are still in the folder: " +
		"keep without a branch, or commit them yourself",
)

func (r repo) ownChanges(
	ctx context.Context,
	result taskSnapshot,
	scratch string,
) (string, error) {
	state := result.state
	root, err := r.output(ctx, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	top := repo{dir: root}
	start := []string{"read-tree", "--empty"}
	if state.BaseHead != "" {
		head, err := top.output(ctx, nil, "rev-parse", "--verify", state.BaseHead+"^{tree}")
		if err != nil {
			return "", err
		}
		if head == state.BaseTree {
			return result.tree, nil
		}
		start = []string{"read-tree", state.BaseHead}
	}
	index := filepath.Join(scratch, "keep-index")
	defer func() { _ = os.Remove(index) }()
	env := []string{"GIT_INDEX_FILE=" + index}
	if err := top.run(ctx, env, io.Discard, start...); err != nil {
		return "", err
	}
	if err := top.apply(ctx, index, [2]string{state.BaseTree, result.tree}); err != nil {
		return "", err
	}
	return top.output(ctx, env, "write-tree")
}

func (r repo) apply(ctx context.Context, index string, trees [2]string) error {
	env := []string{"GIT_INDEX_FILE=" + index}
	var changes bytes.Buffer
	if err := r.run(ctx, nil, &changes, "diff-tree", "-r", "-p", "--binary", "--full-index",
		trees[0], trees[1]); err != nil {
		return err
	}
	if changes.Len() == 0 {
		return nil
	}
	patch := index + ".patch"
	defer func() { _ = os.Remove(patch) }()
	if err := os.WriteFile(patch, changes.Bytes(), fileMode); err != nil {
		return err
	}
	args := []string{"apply", "--cached", "--whitespace=nowarn"}
	if r.run(ctx, env, io.Discard, append(args, patch)...) != nil &&
		r.run(ctx, env, io.Discard, append(args, "--3way", patch)...) != nil {
		return errBuildsOnUncommitted
	}
	return nil
}

func (s Store) recordResult(
	ctx context.Context,
	result taskSnapshot,
	branch string,
) (*State, error) {
	state, after := result.state, result.tree
	r := repo{dir: state.Dir}
	if r.alreadyKept(ctx, state, branch, after) {
		return state, nil
	}
	if err := r.freeBranch(ctx, branch); err != nil {
		return nil, err
	}
	commit, err := r.record(ctx, state, after, saved{KeptRef(state.Name), "Result of agent task "})
	if err == nil {
		err = r.branch(ctx, branch, commit)
	}
	if err != nil {
		return nil, err
	}
	state.Kept, state.KeptBranch, state.KeptCommit = true, branch, commit
	return state, s.save(state)
}

func (s Store) Bundle(ctx context.Context, name string, have []string, out io.Writer) error {
	state, err := s.Resolve(name)
	if err != nil {
		return err
	}
	if !state.Kept || state.KeptCommit == "" {
		return fmt.Errorf("task %s has no kept result to hand over; keep it first", state.Name)
	}
	r := repo{dir: state.Dir}
	args := []string{"bundle", "create", "--quiet", "-", KeptRef(state.Name)}
	for _, commit := range have {
		if !commitPattern.MatchString(commit) || commit == state.KeptCommit {
			continue
		}
		if r.run(ctx, nil, io.Discard, "cat-file", "-e", commit+"^{commit}") == nil {
			args = append(args, "^"+commit)
		}
	}
	return r.run(ctx, nil, out, args...)
}

func (r repo) alreadyKept(ctx context.Context, state *State, branch, tree string) bool {
	if !state.Kept || branch == "" || state.KeptBranch != branch || state.KeptCommit == "" {
		return false
	}
	tip, err := r.output(ctx, nil, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil || tip != state.KeptCommit {
		return false
	}
	kept, err := r.output(ctx, nil, "rev-parse", "--verify", "--quiet", tip+"^{tree}")
	return err == nil && kept == tree
}

func keepable(state *State) error {
	switch {
	case state.Active():
		return fmt.Errorf("task %s is still running; wait for it or stop it first", state.Name)
	case state.BaseTree == "":
		return errors.New(
			"this task's folder is not a git repository; its changes are in the folder",
		)
	case state.Discarded:
		return fmt.Errorf("task %s was discarded; its result is under %s",
			state.Name, DiscardedRef(state.Name))
	}
	return nil
}

func (r repo) freeBranch(ctx context.Context, branch string) error {
	if branch == "" {
		return nil
	}
	if err := r.run(ctx, nil, io.Discard, "check-ref-format", "--branch", branch); err != nil {
		return fmt.Errorf("invalid branch name %q", branch)
	}
	if _, err := r.output(ctx, nil, "rev-parse", "--verify", "--quiet",
		"refs/heads/"+branch); err == nil {
		return fmt.Errorf("branch %s already exists", branch)
	}
	return nil
}

func (r repo) branch(ctx context.Context, branch, commit string) error {
	if branch == "" {
		return nil
	}
	return r.run(ctx, nil, io.Discard, "branch", "--", branch, commit)
}

func (r repo) keepRef(ctx context.Context, state *State, tree string) error {
	_, err := r.record(ctx, state, tree,
		saved{DiscardedRef(state.Name), "Discarded result of agent task "})
	return err
}

type saved struct {
	ref     string
	subject string
}

func (r repo) record(ctx context.Context, state *State, tree string, as saved) (string, error) {
	args := []string{
		"-c", "user.name=Devsy", "-c", "user.email=devsy@localhost",
		"commit-tree", tree, "-m", as.subject + state.Name,
	}
	if state.BaseHead != "" {
		args = append(args, "-p", state.BaseHead)
	}
	commit, err := r.output(ctx, nil, args...)
	if err != nil {
		return "", fmt.Errorf("save the result: %w", err)
	}
	return commit, r.run(ctx, nil, io.Discard, "update-ref", as.ref, commit)
}

func DiscardedRef(name string) string { return refPrefix + name + "/discarded" }

func KeptRef(name string) string { return refPrefix + name + "/kept" }
