package batch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/restricted"
	"golang.org/x/sync/errgroup"
)

const (
	cleanupTimeout   = 3 * time.Minute
	repoVariable     = "DEVSY_BATCH_REPO"
	maxSnapshotBytes = 1 << 10
)

type Runner struct {
	Store      Store
	Workspaces Workspaces
	KeepFailed bool
	Progress   func(repo Repo, step string)

	git   hostGit
	mu    sync.Mutex
	batch *Batch
}

func (r *Runner) Run(ctx context.Context, b *Batch) error {
	env, err := passedEnv(b.Options.PassEnv)
	if err != nil {
		return err
	}
	r.batch = b
	if err := r.Store.Save(b); err != nil {
		return err
	}
	group := errgroup.Group{}
	group.SetLimit(b.Options.Parallel)
	for _, repo := range b.Repos {
		if !repo.needsRun() {
			continue
		}
		group.Go(func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return r.runRepo(ctx, repo, env)
		})
	}
	err = group.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func passedEnv(names []string) ([]string, error) {
	env := make([]string, 0, len(names))
	for _, name := range names {
		value, ok := os.LookupEnv(name)
		if !ok {
			return nil, fmt.Errorf("environment variable %s is not set", name)
		}
		env = append(env, name+"="+value)
	}
	return env, nil
}

func (r *Runner) update(repo *Repo, change func(*Repo), step string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	change(repo)
	if r.Progress != nil {
		r.Progress(*repo, step)
	}
	return r.Store.Save(r.batch)
}

func (r *Runner) explain(parent, timed context.Context, err error) error {
	switch {
	case parent.Err() != nil:
		return errors.New("interrupted")
	case errors.Is(timed.Err(), context.DeadlineExceeded):
		return fmt.Errorf("timed out after %s", r.batch.Options.Timeout)
	default:
		return err
	}
}

type repoRun struct {
	runner *Runner
	repo   *Repo
	paths  paths
	env    []string
	log    *maskedWriter
}

func (r *Runner) runRepo(ctx context.Context, repo *Repo, env []string) error {
	err := r.update(repo, func(repo *Repo) {
		repo.Status, repo.Error, repo.Warning = StatusRunning, "", ""
	}, "starting")
	if err != nil {
		return err
	}
	timed, cancel := context.WithTimeout(ctx, r.batch.Options.Timeout)
	defer cancel()

	status, runErr := r.attempt(timed, repo, env)
	if runErr != nil {
		runErr = r.explain(ctx, timed, runErr)
	}
	return r.update(repo, func(repo *Repo) {
		repo.Status = status
		if runErr != nil {
			repo.Error = runErr.Error()
		}
	}, string(status))
}

func (r *Runner) attempt(ctx context.Context, repo *Repo, env []string) (status Status, err error) {
	paths := r.Store.repoPaths(r.batch.Name, repo)
	if err := os.RemoveAll(paths.dir); err != nil {
		return StatusFailed, fmt.Errorf("remove the previous attempt: %w", err)
	}
	if err := os.MkdirAll(paths.dir, dirPerm); err != nil {
		return StatusFailed, fmt.Errorf("create repository directory: %w", err)
	}
	file, err := os.OpenFile(paths.log, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, filePerm)
	if err != nil {
		return StatusFailed, fmt.Errorf("create log: %w", err)
	}
	defer func() { _ = file.Close() }()

	run := &repoRun{runner: r, repo: repo, paths: paths, env: env, log: newMaskedWriter(file, env)}
	defer run.log.Flush()

	if err := r.Workspaces.Delete(ctx, repo.Workspace, run.log); err != nil {
		return StatusFailed, fmt.Errorf("remove a leftover workspace: %w", err)
	}
	status, err = run.execute(ctx)
	if err != nil {
		run.note("error: " + err.Error())
	}
	run.cleanup(status)
	return status, err
}

func (run *repoRun) execute(ctx context.Context) (Status, error) {
	if err := run.start(ctx); err != nil {
		return StatusFailed, err
	}
	if err := run.change(ctx); err != nil {
		return StatusFailed, err
	}
	if run.repo.Files == 0 {
		return StatusUnchanged, nil
	}
	if err := run.test(ctx); err != nil {
		return StatusTestsFailed, fmt.Errorf("tests failed: %w", err)
	}
	return StatusChanged, nil
}

func (run *repoRun) step(name string) error {
	run.note("== " + name)
	return run.runner.update(run.repo, func(*Repo) {}, name)
}

func (run *repoRun) note(line string) {
	_, _ = fmt.Fprintln(run.log, line)
}

func (run *repoRun) start(ctx context.Context) error {
	if err := run.step("cloning"); err != nil {
		return err
	}
	cloned := *run.repo
	if err := run.runner.git.prepare(ctx, &cloned, run.paths); err != nil {
		return err
	}
	err := run.runner.update(run.repo, func(repo *Repo) {
		repo.Base, repo.BaseBranch = cloned.Base, cloned.BaseBranch
		repo.Tree, repo.Files, repo.Insertions, repo.Deletions = "", 0, 0, 0
	}, "cloned")
	if err != nil {
		return err
	}
	if err := run.checkSource(); err != nil {
		return err
	}
	if err := run.step("starting workspace"); err != nil {
		return err
	}
	err = run.runner.Workspaces.Up(ctx, UpRequest{
		ID: run.repo.Workspace, Dir: run.paths.checkout,
		Options: run.runner.batch.Options, Log: run.log,
	})
	if err != nil {
		return fmt.Errorf("start workspace: %w", err)
	}
	return nil
}

func (run *repoRun) checkSource() error {
	options := run.runner.batch.Options
	if options.Trusted {
		return nil
	}
	spec, err := devcontainer.ParseSourceSpec(options.Devcontainer)
	if err != nil {
		return err
	}
	if spec == nil {
		spec = &devcontainer.SourceSpec{}
	}
	return restricted.CheckSource(run.paths.checkout, spec.Path, spec.ID)
}

func (run *repoRun) exec(ctx context.Context, script string, stdout io.Writer) error {
	return run.runner.Workspaces.Exec(ctx, run.repo.Workspace, Streams{
		Script: script, Stdout: stdout, Stderr: run.log,
	})
}

func (run *repoRun) userExec(ctx context.Context, body string, shebang bool) error {
	env := append([]string{repoVariable + "=" + run.repo.URL}, run.env...)
	script, err := userScript{body: body, env: env, shebang: shebang}.render()
	if err != nil {
		return err
	}
	return run.exec(ctx, script, run.log)
}

func (run *repoRun) snapshot(ctx context.Context) (string, error) {
	out := &limitedBuffer{limit: maxSnapshotBytes}
	if err := run.exec(ctx, snapshotScript, out); err != nil {
		return "", fmt.Errorf("record the workspace files: %w", err)
	}
	tree := strings.TrimSpace(out.String())
	if !objectRegex.MatchString(tree) {
		return "", fmt.Errorf("record the workspace files: unexpected output %q", Printable(tree))
	}
	return tree, nil
}

func (run *repoRun) change(ctx context.Context) error {
	before, err := run.snapshot(ctx)
	if err != nil {
		return err
	}
	if err := run.step("running change"); err != nil {
		return err
	}
	if err := run.userExec(ctx, run.runner.batch.Options.Script, true); err != nil {
		return fmt.Errorf("change script: %w", err)
	}
	after, err := run.snapshot(ctx)
	if err != nil || before == after {
		return err
	}
	return run.collect(ctx, before, after)
}

func (run *repoRun) collect(ctx context.Context, before, after string) error {
	out := &limitedBuffer{limit: maxPatchBytes}
	if err := run.exec(ctx, diffScript(before, after), out); err != nil {
		return fmt.Errorf("collect the diff: %w", err)
	}
	patch := out.String()
	for _, entry := range run.env {
		name, value, _ := strings.Cut(entry, "=")
		if len(value) >= minSecretBytes && strings.Contains(patch, value) {
			return fmt.Errorf("the diff contains the value of %s, so it was discarded", name)
		}
	}
	if err := os.WriteFile(run.paths.patch, []byte(patch), filePerm); err != nil {
		return fmt.Errorf("save the diff: %w", err)
	}
	applied := *run.repo
	var err error
	applied.Tree, err = run.runner.git.applyPatch(ctx, &applied, run.paths)
	if err != nil {
		return fmt.Errorf("apply the diff to %s: %w", applied.BaseBranch, err)
	}
	if err := run.runner.git.stat(ctx, &applied, run.paths); err != nil {
		return err
	}
	return run.runner.update(run.repo, func(repo *Repo) {
		repo.Tree, repo.Files = applied.Tree, applied.Files
		repo.Insertions, repo.Deletions = applied.Insertions, applied.Deletions
	}, "diff collected")
}

func (run *repoRun) test(ctx context.Context) error {
	command := run.repo.TestCommand
	if command == "" {
		command = run.runner.batch.Options.TestCommand
	}
	if command == "" {
		return nil
	}
	if err := run.step("running tests"); err != nil {
		return err
	}
	return run.userExec(ctx, command, false)
}

func (run *repoRun) cleanup(status Status) {
	failed := status == StatusFailed || status == StatusTestsFailed
	if failed && run.runner.KeepFailed {
		run.note("kept workspace " + run.repo.Workspace)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	err := run.runner.Workspaces.Delete(ctx, run.repo.Workspace, run.log)
	if err == nil {
		err = os.RemoveAll(run.paths.checkout)
	}
	if err == nil {
		return
	}
	run.note("cleanup failed: " + err.Error())
	_ = run.runner.update(run.repo, func(repo *Repo) {
		repo.Warning = "cleanup failed: " + err.Error()
	}, "cleanup failed")
}
