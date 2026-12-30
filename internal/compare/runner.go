package compare

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/devsy-org/devsy/internal/batch"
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
	Workspaces  func(provider string) batch.Workspaces
	RetryFailed bool
	Secret      SecretLookup
	Progress    func(candidate Candidate, step string)

	mu sync.Mutex
	c  *Comparison
}

func (r *Runner) Run(ctx context.Context, c *Comparison) error {
	env, err := r.environment(c)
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
	return r.runAll(ctx, env)
}

func (r *Runner) Answer(ctx context.Context, c *Comparison, cand *Candidate, answer string) error {
	if cand.State != StateWaiting || !cand.WorkspaceKept {
		return fmt.Errorf("candidate %s is %s, not waiting for input", cand.ID, cand.State)
	}
	env, err := r.environment(c)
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
	return run.finish(ctx, timed, &answer)
}

func (r *Runner) Delete(ctx context.Context, c *Comparison, log io.Writer) error {
	var failures []error
	for _, cand := range c.Candidates {
		if err := r.Workspaces(c.ProviderFor(cand)).Delete(ctx, cand.Workspace, log); err != nil {
			failures = append(failures, fmt.Errorf("delete workspace %s: %w", cand.Workspace, err))
		}
	}
	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	return r.Store.Remove(c.Name)
}

func (r *Runner) runAll(ctx context.Context, env []string) error {
	warm, gate := make(chan struct{}), make(chan struct{})
	close(gate)
	var once sync.Once
	release := func() { once.Do(func() { close(warm) }) }
	group := errgroup.Group{}
	group.SetLimit(r.c.Options.Parallel)
	for _, cand := range r.c.Candidates {
		if !cand.needsRun(r.RetryFailed) {
			continue
		}
		wait := gate
		gate = warm
		group.Go(func() error {
			select {
			case <-ctx.Done():
				return nil
			case <-wait:
				return r.runCandidate(ctx, cand, env, release)
			}
		})
	}
	err := group.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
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
	run := &candidateRun{
		runner: r, cand: cand, workspaces: r.Workspaces(r.c.ProviderFor(cand)),
		paths: p, env: env, log: log, tail: tail,
	}
	return run, func() {
		log.Flush()
		_ = file.Close()
	}, nil
}

func (r *Runner) runCandidate(
	ctx context.Context, cand *Candidate, env []string, release func(),
) error {
	defer release()
	if cand.Unsaved {
		again, err := r.saveAgain(ctx, cand, env, release)
		if err != nil || !again {
			return err
		}
	}
	err := r.update(cand, func(cand *Candidate) {
		*cand = Candidate{
			ID: cand.ID, Agent: cand.Agent, Try: cand.Try, Workspace: cand.Workspace,
			Provider: cand.Provider, State: StateRunning,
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
		return run.startFailed(ctx, err)
	}
	return run.finish(ctx, timed, nil)
}

func (r *Runner) saveAgain(
	ctx context.Context, cand *Candidate, env []string, release func(),
) (runAgain bool, err error) {
	p := r.Store.candidatePaths(r.c.Name, cand)
	if _, err := os.Stat(p.checkout); errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	run, closeLog, err := r.open(cand, env, os.O_APPEND)
	if err != nil {
		return false, r.fail(cand, err)
	}
	defer closeLog()
	timed, cancel := context.WithTimeout(ctx, r.c.Options.Timeout)
	defer cancel()
	if err := r.update(cand, func(cand *Candidate) {
		cand.State, cand.Error = StateRunning, ""
	}, "saving the earlier change"); err != nil {
		return false, err
	}
	saveErr := run.up(timed)
	release()
	if saveErr == nil {
		saveErr = run.save(ctx, timed)
		if saveErr != nil && r.RetryFailed && ctx.Err() == nil {
			run.note("discarding the unsaved change: " + saveErr.Error())
			return true, nil
		}
	}
	result := outcome{state: cand.Outcome, text: cand.OutcomeError, code: cand.ExitCode}
	return false, run.complete(timed, result, saveErr)
}

func (r *Runner) fail(cand *Candidate, err error) error {
	return r.update(cand, func(cand *Candidate) {
		cand.State, cand.Error = StateFailed, err.Error()
	}, string(StateFailed))
}

type outcome struct {
	state   State
	text    string
	code    int
	seconds float64
}

const exitCommandNotFound = 127

func (r *Runner) classify(parent, timed context.Context, err error, agent Agent) outcome {
	switch {
	case parent.Err() != nil:
		return outcome{state: StateCancelled, text: "interrupted"}
	case errors.Is(timed.Err(), context.DeadlineExceeded):
		return outcome{
			state: StateFailed,
			text:  fmt.Sprintf("timed out after %s", r.c.Options.Timeout),
		}
	case err == nil:
		return outcome{state: StateChanged}
	}
	exit, ok := errors.AsType[*exec.ExitError](err)
	if !ok || exit.ExitCode() <= 0 {
		return outcome{state: StateFailed, text: err.Error()}
	}
	return agent.exited(exit.ExitCode())
}

func (a Agent) exited(code int) outcome {
	switch code {
	case a.WaitingExit:
		return outcome{state: StateWaiting, text: "the agent stopped to ask for input", code: code}
	case a.LoginExit:
		return outcome{state: StateNoLogin, text: "the agent is not signed in", code: code}
	case exitCommandNotFound:
		text := "agent not installed in this workspace (command not found)"
		return outcome{state: StateFailed, text: text, code: code}
	default:
		text := fmt.Sprintf("the agent exited with status %d", code)
		return outcome{state: StateFailed, text: text, code: code}
	}
}
