package compare

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/restricted"
	"github.com/devsy-org/devsy/pkg/devcontainer"
	"github.com/devsy-org/devsy/pkg/flags/names"
	"golang.org/x/sync/errgroup"
)

const (
	cleanupTimeout = 3 * time.Minute
	captureTimeout = 2 * time.Minute
	maxTreeBytes   = 1 << 10
	maxTailBytes   = 4 << 10
)

type Runner struct {
	Store       Store
	Workspaces  batch.Workspaces
	RetryFailed bool
	Progress    func(candidate Candidate, step string)

	mu sync.Mutex
	c  *Comparison
}

func (r *Runner) Run(ctx context.Context, c *Comparison) error {
	env, err := batch.PassedEnv(c.Options.PassEnv)
	if err != nil {
		return err
	}
	r.c = c
	c.PID = os.Getpid()
	if err := r.Store.Save(c); err != nil {
		return err
	}
	defer r.clearPID()
	if c.Base == "" {
		if err := r.prepareSource(ctx, c); err != nil {
			return fmt.Errorf("copy %s: %w", c.Options.Source, err)
		}
		if err := r.Store.Save(c); err != nil {
			return err
		}
	}
	warm := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(warm) }) }
	group := errgroup.Group{}
	group.SetLimit(c.Options.Parallel)
	first := true
	for _, cand := range c.Candidates {
		if !cand.needsRun(r.RetryFailed) {
			continue
		}
		warmer := first
		first = false
		group.Go(func() error {
			if !warmer {
				select {
				case <-warm:
				case <-ctx.Done():
				}
			}
			if ctx.Err() != nil {
				return nil
			}
			return r.runCandidate(ctx, cand, env, release)
		})
	}
	err = group.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (r *Runner) Answer(ctx context.Context, c *Comparison, cand *Candidate, answer string) error {
	if cand.State != StateWaiting || !cand.WorkspaceKept {
		return fmt.Errorf("candidate %s is %s, not waiting for input", cand.ID, cand.State)
	}
	env, err := batch.PassedEnv(c.Options.PassEnv)
	if err != nil {
		return err
	}
	r.c = c
	c.PID = os.Getpid()
	defer r.clearPID()
	run, closeLog, err := r.open(cand, env, os.O_APPEND)
	if err != nil {
		return err
	}
	defer closeLog()
	if err := r.update(cand, func(cand *Candidate) {
		cand.State, cand.Error, cand.Warning = StateRunning, "", ""
	}, "answering"); err != nil {
		return err
	}
	timed, cancel := context.WithTimeout(ctx, c.Options.Timeout)
	defer cancel()
	return run.agentAndCollect(ctx, timed, &answer)
}

func (r *Runner) clearPID() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.c.PID = 0
	_ = r.Store.Save(r.c)
}

func (r *Runner) update(cand *Candidate, change func(*Candidate), step string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	change(cand)
	cand.Step = step
	if r.Progress != nil {
		r.Progress(*cand, step)
	}
	return r.Store.Save(r.c)
}

type candidateRun struct {
	runner *Runner
	cand   *Candidate
	paths  paths
	env    []string
	log    *batch.MaskedWriter
	tail   *tailWriter
}

func (r *Runner) open(cand *Candidate, env []string, mode int) (*candidateRun, func(), error) {
	p := r.Store.candidatePaths(r.c.Name, cand)
	if err := os.MkdirAll(p.dir, batch.DirPerm); err != nil {
		return nil, nil, fmt.Errorf("create candidate directory: %w", err)
	}
	file, err := os.OpenFile(p.log, os.O_CREATE|os.O_WRONLY|mode, batch.FilePerm)
	if err != nil {
		return nil, nil, fmt.Errorf("create log: %w", err)
	}
	tail := &tailWriter{}
	log := batch.NewMaskedWriter(io.MultiWriter(file, tail), env)
	run := &candidateRun{runner: r, cand: cand, paths: p, env: env, log: log, tail: tail}
	return run, func() {
		log.Flush()
		_ = file.Close()
	}, nil
}

func (r *Runner) runCandidate(
	ctx context.Context, cand *Candidate, env []string, release func(),
) error {
	defer release()
	err := r.update(cand, func(cand *Candidate) {
		*cand = Candidate{
			ID: cand.ID, Agent: cand.Agent, Try: cand.Try, Workspace: cand.Workspace,
			State: StateRunning,
		}
	}, "starting")
	if err != nil {
		return err
	}
	p := r.Store.candidatePaths(r.c.Name, cand)
	if err := os.RemoveAll(p.dir); err != nil {
		return r.fail(cand, fmt.Errorf("remove the previous attempt: %w", err))
	}
	run, closeLog, err := r.open(cand, env, os.O_TRUNC)
	if err != nil {
		return r.fail(cand, err)
	}
	defer closeLog()
	timed, cancel := context.WithTimeout(ctx, r.c.Options.Timeout)
	defer cancel()

	if err := run.start(timed, release); err != nil {
		run.note("error: " + err.Error())
		state, text := StateFailed, err.Error()
		if ctx.Err() != nil {
			state, text = StateCancelled, "interrupted"
		}
		kept := run.cleanup(state, true)
		return r.update(cand, func(cand *Candidate) {
			cand.State, cand.Error, cand.WorkspaceKept = state, text, kept
		}, string(state))
	}
	return run.agentAndCollect(ctx, timed, nil)
}

func (r *Runner) fail(cand *Candidate, err error) error {
	return r.update(cand, func(cand *Candidate) {
		cand.State, cand.Error = StateFailed, err.Error()
	}, string(StateFailed))
}

func (run *candidateRun) step(name string) error {
	run.note("== " + name)
	return run.runner.update(run.cand, func(*Candidate) {}, name)
}

func (run *candidateRun) note(line string) {
	_, _ = fmt.Fprintln(run.log, line)
}

func (run *candidateRun) start(ctx context.Context, release func()) error {
	c := run.runner.c
	if err := run.runner.Workspaces.Delete(ctx, run.cand.Workspace, run.log); err != nil {
		return fmt.Errorf("remove a leftover workspace: %w", err)
	}
	if err := run.step("copying"); err != nil {
		return err
	}
	if err := run.runner.checkout(ctx, c, run.paths); err != nil {
		return err
	}
	if err := run.checkSource(); err != nil {
		return err
	}
	if err := run.step("starting workspace"); err != nil {
		return err
	}
	err := run.runner.Workspaces.Up(ctx, batch.UpRequest{
		ID: run.cand.Workspace, Dir: run.paths.checkout, Log: run.log,
		Options: batch.Options{
			Trusted:         c.Options.Trusted,
			Devcontainer:    c.Options.Devcontainer,
			MachineProfile:  c.Options.MachineProfile,
			ProviderOptions: c.Options.ProviderOptions,
			Secrets:         c.Options.Secrets,
			Env:             c.Options.Env,
		},
		Extra: upExtra(c.Options),
	})
	release()
	if err != nil {
		return fmt.Errorf("start workspace: %w", err)
	}
	if c.Options.SetupCommand != "" {
		if err := run.step("running setup"); err != nil {
			return err
		}
		if err := run.userExec(ctx, c.Options.SetupCommand, nil); err != nil {
			return fmt.Errorf("setup command: %w", err)
		}
	}
	before, err := run.snapshot(ctx)
	if err != nil {
		return err
	}
	return run.runner.update(run.cand, func(cand *Candidate) { cand.Before = before }, "ready")
}

func upExtra(options Options) []string {
	var extra []string
	if options.Trusted {
		extra = append(extra, names.Flag(names.Trust))
	}
	if options.PrebuildRepo != "" {
		extra = append(extra, names.FlagValue(names.PrebuildRepo, options.PrebuildRepo))
	}
	return extra
}

func (run *candidateRun) checkSource() error {
	options := run.runner.c.Options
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

func (run *candidateRun) exec(ctx context.Context, script string, stdout io.Writer) error {
	return run.runner.Workspaces.Exec(ctx, run.cand.Workspace, batch.Streams{
		Script: script, Stdout: stdout, Stderr: run.log,
	})
}

func (run *candidateRun) userExec(ctx context.Context, body string, extra []string) error {
	c := run.runner.c
	env := []string{
		TaskVariable + "=" + c.Options.Task,
		CandidateVariable + "=" + run.cand.ID,
		TryVariable + "=" + strconv.Itoa(run.cand.Try),
	}
	env = append(append(env, extra...), run.env...)
	script, err := batch.RenderScript(body, env, false)
	if err != nil {
		return err
	}
	return run.exec(ctx, script, run.log)
}

func (run *candidateRun) snapshot(ctx context.Context) (string, error) {
	out := batch.NewLimitedBuffer(maxTreeBytes)
	if err := run.exec(ctx, batch.SnapshotScript, out); err != nil {
		return "", fmt.Errorf("record the workspace files: %w", err)
	}
	tree := strings.TrimSpace(out.String())
	if !batch.IsObject(tree) {
		return "", fmt.Errorf("record the workspace files: unexpected output %q",
			batch.Printable(tree))
	}
	return tree, nil
}

func (run *candidateRun) agentAndCollect(parent, timed context.Context, answer *string) error {
	c := run.runner.c
	agent := c.agent(run.cand.Agent)
	if err := run.step("running agent"); err != nil {
		return err
	}
	body, extra := agent.Command, []string(nil)
	if answer != nil {
		body = "printf '%s\\n' \"$" + AnswerVariable + "\" | {\n" + agent.Command + "\n}"
		extra = []string{AnswerVariable + "=" + *answer}
	}
	run.tail.record(true)
	started := time.Now()
	agentErr := run.userExec(timed, body, extra)
	seconds := time.Since(started).Seconds()
	run.log.Flush()
	run.tail.record(false)

	state, text, code := classify(parent, timed, agentErr, agent, c.Options.Timeout)
	if text != "" {
		run.note("agent: " + text)
	}
	saved, warning := true, ""
	captureCtx, cancel := timed, func() {}
	if timed.Err() != nil {
		captureCtx, cancel = context.WithTimeout(context.WithoutCancel(parent), captureTimeout)
	}
	if err := run.capture(captureCtx); err != nil {
		saved, warning = false, "the changes could not be saved, so the copy is kept: "+err.Error()
		run.note("error: " + err.Error())
	}
	cancel()
	if state == StateChanged && saved && run.cand.Files == 0 {
		state = StateUnchanged
	}
	tests, testSeconds := "", 0.0
	if state == StateChanged && saved && c.Options.TestCommand != "" {
		tests, testSeconds = run.test(timed)
	}
	kept := run.cleanup(state, saved)
	last := run.tail.last()
	return run.runner.update(run.cand, func(cand *Candidate) {
		cand.State, cand.Error, cand.ExitCode = state, text, code
		cand.Warning, cand.LastOutput = warning, last
		cand.AgentSeconds += seconds
		cand.Tests, cand.TestSeconds = tests, testSeconds
		cand.WorkspaceKept = kept
	}, string(state))
}

func classify(
	parent, timed context.Context, err error, agent Agent, timeout time.Duration,
) (State, string, int) {
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	}
	switch {
	case parent.Err() != nil:
		return StateCancelled, "interrupted", code
	case errors.Is(timed.Err(), context.DeadlineExceeded):
		return StateFailed, fmt.Sprintf("timed out after %s", timeout), code
	case err == nil:
		return StateChanged, "", 0
	case agent.WaitingExit != 0 && code == agent.WaitingExit:
		return StateWaiting, "the agent stopped to ask for input", code
	case agent.LoginExit != 0 && code == agent.LoginExit:
		return StateNoLogin, "the agent is not signed in", code
	case code != 0:
		return StateFailed, fmt.Sprintf("the agent exited with status %d", code), code
	default:
		return StateFailed, err.Error(), code
	}
}

func (run *candidateRun) capture(ctx context.Context) error {
	before := run.cand.Before
	if before == "" {
		return nil
	}
	after, err := run.snapshot(ctx)
	if err != nil {
		return err
	}
	if after == before {
		_ = os.Remove(run.paths.patch)
		return run.runner.update(run.cand, func(cand *Candidate) {
			cand.Tree, cand.Files, cand.Insertions, cand.Deletions = "", 0, 0, 0
		}, "no changes")
	}
	out := batch.NewLimitedBuffer(batch.MaxPatchBytes)
	if err := run.exec(ctx, batch.DiffScript(before, after), out); err != nil {
		return fmt.Errorf("collect the diff: %w", err)
	}
	patch := out.String()
	for _, entry := range run.env {
		name, value, _ := strings.Cut(entry, "=")
		if len(value) >= batch.MinSecretBytes && strings.Contains(patch, value) {
			return fmt.Errorf("the diff contains the value of %s", name)
		}
	}
	if err := os.WriteFile(run.paths.patch, []byte(patch), batch.FilePerm); err != nil {
		return fmt.Errorf("save the diff: %w", err)
	}
	applied := *run.cand
	if err := run.runner.applyPatch(ctx, run.runner.c, &applied, run.paths); err != nil {
		return fmt.Errorf("apply the diff to the base: %w", err)
	}
	return run.runner.update(run.cand, func(cand *Candidate) {
		cand.Tree, cand.Files = applied.Tree, applied.Files
		cand.Insertions, cand.Deletions = applied.Insertions, applied.Deletions
	}, "changes saved")
}

func (run *candidateRun) test(ctx context.Context) (string, float64) {
	if err := run.step("running tests"); err != nil {
		return "", 0
	}
	started := time.Now()
	err := run.userExec(ctx, run.runner.c.Options.TestCommand, nil)
	seconds := time.Since(started).Seconds()
	if err != nil {
		run.note("tests failed: " + err.Error())
		return TestsFailed, seconds
	}
	return TestsPassed, seconds
}

func (run *candidateRun) cleanup(state State, saved bool) bool {
	if run.runner.c.Options.KeepWorkspaces || !saved || state == StateWaiting {
		run.note("kept workspace " + run.cand.Workspace)
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	err := run.runner.Workspaces.Delete(ctx, run.cand.Workspace, run.log)
	if err == nil {
		err = os.RemoveAll(run.paths.checkout)
	}
	if err != nil {
		run.note("cleanup failed: " + err.Error())
		return true
	}
	return false
}

type tailWriter struct {
	mu   sync.Mutex
	on   bool
	data []byte
}

func (t *tailWriter) record(on bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.on = on
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.on {
		t.data = append(t.data, p...)
		if len(t.data) > maxTailBytes {
			t.data = t.data[len(t.data)-maxTailBytes:]
		}
	}
	return len(p), nil
}

func (t *tailWriter) last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(t.data)), "\n")
	line := strings.TrimSpace(batch.Printable(lines[len(lines)-1]))
	if len(line) > maxOutputNote {
		line = line[:maxOutputNote] + "..."
	}
	return line
}

func (r *Runner) Delete(ctx context.Context, c *Comparison, log io.Writer) error {
	var failures []error
	for _, cand := range c.Candidates {
		if err := r.Workspaces.Delete(ctx, cand.Workspace, log); err != nil {
			failures = append(failures, fmt.Errorf("delete workspace %s: %w", cand.Workspace, err))
		}
	}
	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	return r.Store.Remove(c.Name)
}
