package agenttask

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type agentResult struct {
	code     int
	err      error
	stopped  bool
	timedOut bool
	last     string
	tail     string
	message  string
	question question
}

func (v Supervisor) agent(ctx context.Context, state *State) agentResult {
	out, err := os.OpenFile(v.Store.OutputPath(state.Name),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, fileMode)
	if err != nil {
		return agentResult{err: err}
	}
	defer func() { _ = out.Close() }()
	writer := newLineWriter(out, maskedValues())
	if len(state.LoginText) > 0 {
		writer.tail = make([]byte, 0, tailBytes)
	}

	next, err := v.plan(state, writer)
	if err != nil {
		return agentResult{err: err}
	}
	offset := int64(0)
	if info, err := out.Stat(); err == nil {
		offset = info.Size()
	}
	cmd := agentCommand(ctx, state, next, writer)
	if err := cmd.Start(); err != nil {
		return agentResult{err: err}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	result := agentResult{}
	waitErr := result.await(ctx, state, cmd.Process.Pid, done)
	writer.Flush()
	result.readMessage(writer, v.finalMessage(state, offset))
	result.last, result.tail = writer.last, string(writer.tail)
	if exit, ok := errors.AsType[*exec.ExitError](waitErr); ok {
		result.code = exit.ExitCode()
	} else if waitErr != nil && !errors.Is(waitErr, exec.ErrWaitDelay) {
		result.err = waitErr
	}
	return result
}

func (result *agentResult) readMessage(writer *lineWriter, message string) {
	result.message = lastMessageLine(writer.mask(message))
	found, asked := parseQuestion(message)
	if !asked {
		return
	}
	text := strings.Join(strings.Fields(writer.mask(found.Text)), " ")
	found.Text = clip(writer.mask(text))
	for i, option := range found.Options {
		found.Options[i] = writer.mask(option)
	}
	result.question = found
}

func agentCommand(ctx context.Context, state *State, next turn, out io.Writer) *exec.Cmd {
	//nolint:gosec // G204: the agent command the user chose for this task
	cmd := exec.CommandContext(context.WithoutCancel(ctx), "sh", "-c", next.command)
	cmd.Dir = state.Dir
	cmd.Env = append(os.Environ(),
		TaskVariable+"="+next.task,
		AnswerVariable+"="+state.Answer,
		TurnVariable+"="+strconv.Itoa(state.Turn),
		NameVariable+"="+state.Name,
		SessionVariable+"="+next.session,
		PromptVariable+"="+next.prompt,
	)
	if next.input != "" {
		cmd.Stdin = strings.NewReader(next.input + "\n")
	}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = waitDelay
	ownGroup(cmd)
	return cmd
}

func (result *agentResult) await(
	ctx context.Context,
	state *State,
	pid int,
	done <-chan error,
) error {
	var timeout <-chan time.Time
	if state.TimeoutSeconds > 0 {
		timer := time.NewTimer(time.Duration(state.TimeoutSeconds) * time.Second)
		defer timer.Stop()
		timeout = timer.C
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		result.stopped = true
	case <-timeout:
		result.timedOut = true
	}
	return endGroup(pid, done)
}

func endGroup(pid int, done <-chan error) error {
	signalGroup(pid, softSignal)
	select {
	case err := <-done:
		return err
	case <-time.After(killAfter):
		signalGroup(pid, hardSignal)
		return <-done
	}
}

func (v Supervisor) settle(state *State, result agentResult) {
	now := time.Now().UTC()
	state.Finished, state.KeepsAwake = &now, false
	code := result.code
	state.ExitCode = &code
	state.Status, state.Error = classify(state, result)
	if state.Status == StatusDone || state.Status == StatusWaiting {
		state.Answer, state.Asked = "", ""
	}
	if state.ResumeCommand != "" && state.Status != StatusNoLogin {
		state.SessionID = v.session(state)
	}
	v.ask(state, result)
	if state.BaseTree == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	r := repo{dir: state.Dir}
	after, err := r.snapshot(ctx, v.Store.taskDir(state.Name))
	if err != nil {
		v.note("summarise the change: %v", err)
		return
	}
	total, err := r.stat(ctx, state.BaseTree, after)
	if err != nil {
		v.note("summarise the change: %v", err)
		return
	}
	state.Files, state.Added, state.Removed = total.files, total.added, total.removed
}

func (v Supervisor) ask(state *State, result agentResult) {
	state.Message = result.message
	found := result.question
	switch {
	case found.Text != "" && state.Status == StatusDone:
		state.Status, state.Message = StatusWaiting, found.Text
		state.Question, state.Options = found.Text, found.Options
	case state.Status == StatusWaiting:
		state.Question = result.last
	default:
		return
	}
	state.QuestionID = questionID(state)
}

func classify(state *State, result agentResult) (status Status, text string) {
	switch {
	case result.stopped:
		return StatusStopped, "stopped before the agent finished"
	case result.timedOut:
		return StatusFailed, fmt.Sprintf("the agent did not finish in %ds", state.TimeoutSeconds)
	case result.err != nil:
		return StatusFailed, "run the agent: " + result.err.Error()
	case result.code == 0:
		return StatusDone, ""
	case state.WaitingExit != 0 && result.code == state.WaitingExit:
		return StatusWaiting, ""
	case notSignedIn(state, result.code, result.tail):
		return StatusNoLogin, "the agent is not signed in"
	}
	return StatusFailed, fmt.Sprintf("the agent exited with code %d", result.code)
}

func notSignedIn(state *State, code int, tail string) bool {
	if state.LoginExit != 0 && code == state.LoginExit {
		return true
	}
	for _, text := range state.LoginText {
		if strings.Contains(tail, text) {
			return true
		}
	}
	return false
}
