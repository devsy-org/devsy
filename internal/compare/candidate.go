package compare

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/restricted"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

const maxFailureReason = 1000

type candidateRun struct {
	runner *Runner
	cand   *Candidate
	paths  paths
	env    []string
	log    *batch.MaskedWriter
	tail   *tailWriter
}

func (run *candidateRun) step(name string) error {
	run.note("== " + name)
	return run.runner.update(run.cand, func(*Candidate) {}, name)
}

func (run *candidateRun) note(line string) {
	_, _ = fmt.Fprintln(run.log, line)
}

func (run *candidateRun) start(ctx context.Context, release func()) error {
	if err := run.copy(ctx); err != nil {
		return err
	}
	run.tail.record(true)
	err := run.up(ctx)
	release()
	run.log.Flush()
	run.tail.record(false)
	reason := run.tail.failureReason()
	run.tail.reset()
	if err != nil {
		if reason != "" {
			return fmt.Errorf(
				"start workspace: %s",
				strings.TrimPrefix(reason, "start workspace: "),
			)
		}
		return fmt.Errorf("start workspace: %w", err)
	}
	if err := run.setup(ctx); err != nil {
		return err
	}
	before, err := run.snapshot(ctx)
	if err != nil {
		return err
	}
	return run.runner.update(run.cand, func(cand *Candidate) { cand.Before = before }, "ready")
}

func (run *candidateRun) startFailed(parent context.Context, err error) error {
	run.note("error: " + err.Error())
	state, text := StateFailed, err.Error()
	if parent.Err() != nil {
		state, text = StateCancelled, "interrupted"
	}
	kept := run.runner.c.Options.KeepWorkspaces
	if kept {
		run.note("kept workspace " + run.cand.Workspace)
	} else {
		kept = !run.remove()
	}
	return run.runner.update(run.cand, func(cand *Candidate) {
		cand.State, cand.Error, cand.WorkspaceKept = state, text, kept
	}, string(state))
}

func (run *candidateRun) copy(ctx context.Context) error {
	if err := run.runner.Workspaces.Delete(ctx, run.cand.Workspace, run.log); err != nil {
		return fmt.Errorf("remove a leftover workspace: %w", err)
	}
	if err := run.step("copying"); err != nil {
		return err
	}
	if err := run.runner.checkout(ctx, run.runner.c, run.paths); err != nil {
		return err
	}
	return run.checkSource()
}

func (run *candidateRun) up(ctx context.Context) error {
	if err := run.step("starting workspace"); err != nil {
		return err
	}
	options := run.runner.c.Options
	return run.runner.Workspaces.Up(ctx, batch.UpRequest{
		ID: run.cand.Workspace, Dir: run.paths.checkout, Log: run.log,
		Options: batch.Options{
			Trusted:         options.Trusted,
			Devcontainer:    options.Devcontainer,
			MachineProfile:  options.MachineProfile,
			ProviderOptions: options.ProviderOptions,
			Secrets:         options.Secrets,
			Env:             options.Env,
		},
		Extra: upExtra(options),
	})
}

func upExtra(options Options) []string {
	var extra []string
	if options.Trusted {
		extra = append(extra, names.Flag(names.Trust))
	}
	if options.Provider != "" {
		extra = append(extra, names.FlagValue(names.Provider, options.Provider))
	}
	if options.PrebuildRepo != "" {
		extra = append(extra, names.FlagValue(names.PrebuildRepo, options.PrebuildRepo))
	}
	return extra
}

func (run *candidateRun) setup(ctx context.Context) error {
	command := run.runner.c.Options.SetupCommand
	if command == "" {
		return nil
	}
	if err := run.step("running setup"); err != nil {
		return err
	}
	if err := run.userExec(ctx, command, nil); err != nil {
		return fmt.Errorf("setup command: %w", err)
	}
	return nil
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
	env := []string{
		TaskVariable + "=" + run.runner.c.Options.Task,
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

func (run *candidateRun) finish(parent, timed context.Context, answer *string) error {
	result, err := run.agent(parent, timed, answer)
	if err != nil {
		return err
	}
	return run.complete(timed, result, run.save(parent, timed))
}

func (run *candidateRun) complete(timed context.Context, result outcome, saveErr error) error {
	agentResult := result
	unsaved := saveErr != nil && run.cand.Before != ""
	result = run.settle(result, saveErr)
	tests, testSeconds := "", 0.0
	if result.state == StateChanged && run.runner.c.Options.TestCommand != "" {
		tests, testSeconds = run.test(timed)
	}
	kept := run.release(result.state, saveErr)
	last := run.tail.last()
	return run.runner.update(run.cand, func(cand *Candidate) {
		cand.State, cand.Error, cand.ExitCode = result.state, result.text, result.code
		if last != "" {
			cand.LastOutput = last
		}
		cand.AgentSeconds += result.seconds
		cand.Unsaved, cand.Outcome, cand.OutcomeError = unsaved, "", ""
		if unsaved {
			cand.Outcome, cand.OutcomeError = agentResult.state, agentResult.text
		}
		cand.Tests, cand.TestSeconds = tests, testSeconds
		cand.WorkspaceKept = kept
	}, string(result.state))
}

func (run *candidateRun) settle(result outcome, saveErr error) outcome {
	switch {
	case saveErr != nil && result.state != StateCancelled:
		run.note("error: " + saveErr.Error())
		result.state = StateFailed
		result.text = run.unsavedMessage(saveErr)
	case saveErr != nil:
		run.note("error: " + saveErr.Error())
		result.text = run.unsavedMessage(saveErr)
	case result.state == StateNoLogin && run.cand.Files > 0:
		result.state = StateFailed
		result.text = fmt.Sprintf("the agent exited with status %d", result.code)
	case result.state == StateChanged && run.cand.Files == 0:
		result.state = StateUnchanged
	}
	return result
}

func (run *candidateRun) unsavedMessage(cause error) string {
	text, _, _ := strings.Cut(cause.Error(), "\n")
	return "the change is not saved yet and exists only in the kept copy: run 'devsy agent compare run " +
		run.runner.c.Name + "' to save it without running the agent again (" + text + ")"
}

func (run *candidateRun) release(state State, saveErr error) bool {
	if saveErr != nil || state == StateWaiting || run.runner.c.Options.KeepWorkspaces {
		run.note("kept workspace " + run.cand.Workspace)
		return true
	}
	return !run.remove()
}

func (run *candidateRun) agent(parent, timed context.Context, answer *string) (outcome, error) {
	agent := run.runner.c.agent(run.cand.Agent)
	if err := run.step("running agent"); err != nil {
		return outcome{}, err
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

	result := run.runner.classify(parent, timed, agentErr, agent)
	result.seconds = seconds
	if result.state == StateFailed && result.code != 0 && agent.notSignedIn(run.tail.text()) {
		result.state, result.text = StateNoLogin, "the agent is not signed in"
	}
	if result.text != "" {
		run.note("agent: " + result.text)
	}
	return result, nil
}

func (run *candidateRun) save(parent, timed context.Context) error {
	if run.cand.Before == "" {
		return nil
	}
	if timed.Err() == nil {
		err := run.capture(timed)
		if err == nil || timed.Err() == nil {
			return err
		}
		run.note("saving was interrupted, trying once more")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), captureTimeout)
	defer cancel()
	return run.capture(ctx)
}

func (run *candidateRun) capture(ctx context.Context) error {
	after, err := run.snapshot(ctx)
	if err != nil {
		return err
	}
	if after == run.cand.Before {
		_ = os.Remove(run.paths.patch)
		return run.runner.update(run.cand, func(cand *Candidate) {
			cand.Tree, cand.Files, cand.Insertions, cand.Deletions = "", 0, 0, 0
		}, "no changes")
	}
	if err := run.writePatch(ctx, after); err != nil {
		return err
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

func (run *candidateRun) writePatch(ctx context.Context, after string) error {
	out := batch.NewLimitedBuffer(batch.MaxPatchBytes)
	if err := run.exec(ctx, batch.DiffScript(run.cand.Before, after), out); err != nil {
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
	return nil
}

func (run *candidateRun) test(ctx context.Context) (result string, seconds float64) {
	if err := run.step("running tests"); err != nil {
		return "", 0
	}
	started := time.Now()
	err := run.userExec(ctx, run.runner.c.Options.TestCommand, nil)
	seconds = time.Since(started).Seconds()
	if err != nil && ctx.Err() != nil {
		run.note("tests were interrupted")
		return "", seconds
	}
	if err != nil {
		run.note("tests failed: " + err.Error())
		return TestsFailed, seconds
	}
	return TestsPassed, seconds
}

func (run *candidateRun) remove() bool {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	err := run.runner.Workspaces.Delete(ctx, run.cand.Workspace, run.log)
	if err == nil {
		err = os.RemoveAll(run.paths.checkout)
	}
	if err != nil {
		run.note("cleanup failed: " + err.Error())
		return false
	}
	return true
}

type tailWriter struct {
	mu   sync.Mutex
	on   bool
	data []byte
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

func (t *tailWriter) record(on bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.on = on
}

func (t *tailWriter) text() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.data)
}

func (t *tailWriter) reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = nil
}

func (t *tailWriter) failureReason() string {
	lines := strings.Split(t.text(), "\n")
	for _, line := range slices.Backward(lines) {
		if reason := errorMessage(strings.TrimSpace(line)); reason != "" {
			return clip(reason, maxFailureReason)
		}
	}
	return ""
}

func errorMessage(line string) string {
	if reason, found := strings.CutPrefix(line, "Error: "); found {
		return reason
	}
	if !strings.HasPrefix(line, "{") {
		return ""
	}
	var envelope config.ErrorEnvelope
	if json.Unmarshal([]byte(line), &envelope) != nil || envelope.Kind != config.KindError {
		return ""
	}
	return envelope.Message
}

func (t *tailWriter) last() string {
	lines := strings.Split(strings.TrimSpace(t.text()), "\n")
	return clip(lines[len(lines)-1], maxOutputNote)
}

func clip(text string, limit int) string {
	line := strings.ToValidUTF8(strings.TrimSpace(batch.Printable(text)), "")
	if len(line) > limit {
		line = shorten(line, limit) + "..."
	}
	return line
}
