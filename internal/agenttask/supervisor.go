package agenttask

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	spawnTimeout  = 10 * time.Second
	stopTimeout   = 20 * time.Second
	killAfter     = 10 * time.Second
	waitDelay     = 5 * time.Second
	pollInterval  = 250 * time.Millisecond
	maxPollBytes  = 256 << 10
	maxPollWait   = 60 * time.Second
	maxAnswerSize = 64 << 10
)

var SuperviseArgs = []string{"internal", "agent-task", "supervise"}

type PollResult struct {
	State  *State `json:"state"`
	Offset int64  `json:"offset"`
	Data   []byte `json:"data,omitempty"`
}

func (s Store) Start(ctx context.Context, request Request) (*State, error) {
	if err := ValidName(request.Name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(request.Command) == "" {
		return nil, errors.New("the agent has no command to run")
	}
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	state, err := s.begin(request)
	unlock()
	if err != nil {
		return nil, err
	}
	return s.spawn(ctx, state, request.Env)
}

func (s Store) Continue(ctx context.Context, request Request) (*State, error) {
	if len(request.Answer) > maxAnswerSize {
		return nil, errors.New("the answer is too long")
	}
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	state, err := s.resume(request)
	unlock()
	if err != nil {
		return nil, err
	}
	return s.spawn(ctx, state, request.Env)
}

func (s Store) Stop(ctx context.Context, name string) (*State, error) {
	deadline := time.Now().Add(stopTimeout)
	stop := &stopper{}
	for {
		state, err := s.Resolve(name)
		if err != nil {
			return nil, err
		}
		name = state.Name
		if state.Status == StatusInterrupted {
			return s.markStopped(name)
		}
		if !state.Active() {
			return state, nil
		}
		if err := stop.signal(state); err != nil {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("task %s did not stop in time", name)
		}
		if err := pause(ctx); err != nil {
			return nil, err
		}
	}
}

func (s Store) Poll(
	ctx context.Context,
	name string,
	offset int64,
	wait time.Duration,
) (*PollResult, error) {
	deadline := time.Now().Add(min(wait, maxPollWait))
	for {
		state, err := s.Resolve(name)
		if err != nil {
			return nil, err
		}
		name = state.Name
		offset = within(offset, state.OutputBytes)
		if state.OutputBytes > offset || !state.Active() || !time.Now().Before(deadline) {
			return s.read(state, offset)
		}
		if err := pause(ctx); err != nil {
			return nil, err
		}
	}
}

func (s Store) lock() (func(), error) {
	if err := os.MkdirAll(s.Root, dirMode); err != nil {
		return nil, fmt.Errorf("create the task directory: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(s.Root, lockFile), os.O_CREATE|os.O_RDWR, fileMode)
	if err != nil {
		return nil, err
	}
	if err := lockFileExclusive(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

func (s Store) begin(request Request) (*State, error) {
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	for _, other := range all {
		switch {
		case other.Active():
			return nil, fmt.Errorf(
				"task %s is still working in this folder; wait for it or stop it first",
				other.Name,
			)
		case other.Name == request.Name && !request.Replace:
			return nil, fmt.Errorf(
				"task %s already exists (%s); pick another name or replace it",
				other.Name, other.Status,
			)
		}
	}
	if err := os.RemoveAll(s.taskDir(request.Name)); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	state := &State{
		Name: request.Name, Agent: request.Agent, Task: request.Task,
		Command: request.Command, ResumeCommand: request.ResumeCommand,
		SessionFormat: request.SessionFormat, Dir: s.Dir, Status: StatusRunning, Turn: 1,
		Created: now, Started: now,
		WaitingExit: request.WaitingExit, LoginExit: request.LoginExit,
		LoginText: request.LoginText, TimeoutSeconds: request.TimeoutSeconds,
	}
	return state, s.save(state)
}

func (s Store) resume(request Request) (*State, error) {
	state, err := s.Resolve(request.Name)
	if err != nil {
		return nil, err
	}
	if state.Active() {
		return nil, fmt.Errorf("task %s is still running", state.Name)
	}
	if request.QuestionID != "" && request.QuestionID != state.QuestionID {
		return nil, fmt.Errorf(
			"task %s is no longer asking question %s", state.Name, request.QuestionID)
	}
	if state.Status == StatusNoLogin && state.SessionID == "" {
		state.SessionOffset = state.OutputBytes
	}
	state.Status, state.Turn = StatusRunning, state.Turn+1
	state.Answer, state.Error, state.Message = request.Answer, "", ""
	state.Asked, state.Question, state.QuestionID, state.Options = state.Question, "", "", nil
	state.ExitCode, state.Finished, state.Discarded = nil, nil, false
	state.Kept, state.KeptBranch, state.KeptCommit = false, "", ""
	state.SupervisorPID, state.SupervisorTick = 0, ""
	state.Started = time.Now().UTC()
	return state, s.save(state)
}

func (s Store) spawn(ctx context.Context, state *State, env []string) (*State, error) {
	logPath := filepath.Join(s.taskDir(state.Name), supervisorFile)
	//nolint:gosec // G304: the task's own log file
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, fileMode)
	if err != nil {
		return nil, err
	}
	defer func() { _ = logFile.Close() }()
	cmd, err := s.supervisorCommand(ctx, state, env)
	if err != nil {
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		return nil, s.failStart(state, err)
	}
	go func() { _ = cmd.Wait() }()
	return s.awaitSupervisor(state)
}

func (s Store) awaitSupervisor(state *State) (*State, error) {
	deadline := time.Now().Add(spawnTimeout)
	for {
		current, err := s.Load(state.Name)
		if err == nil && (current.SupervisorPID != 0 || !current.Active()) {
			s.observe(current)
			return current, nil
		}
		if time.Now().After(deadline) {
			return nil, s.failStart(state, errors.New("the supervisor did not start in time"))
		}
		time.Sleep(pollInterval / 5)
	}
}

func (s Store) supervisorCommand(
	ctx context.Context,
	state *State,
	env []string,
) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	masked := make([]string, 0, len(env))
	for _, pair := range env {
		name, _, _ := strings.Cut(pair, "=")
		masked = append(masked, name)
	}
	args := append(append([]string{}, SuperviseArgs...), state.Name)
	//nolint:gosec // G204: runs this program again as the task's supervisor
	cmd := exec.CommandContext(context.WithoutCancel(ctx), exe, args...)
	cmd.Dir = state.Dir
	cmd.Env = append(append(os.Environ(), env...),
		RootVariable+"="+s.Root,
		maskVariable+"="+strings.Join(masked, ","),
	)
	detach(cmd)
	return cmd, nil
}

func (s Store) failStart(state *State, cause error) error {
	state.Status, state.Error = StatusFailed, "start the agent: "+cause.Error()
	return errors.Join(errors.New(state.Error), s.save(state))
}

func (s Store) markStopped(name string) (*State, error) {
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	state, err := s.Observe(name)
	if err != nil || state.Status != StatusInterrupted {
		return state, err
	}
	now := time.Now().UTC()
	state.Status, state.Finished = StatusStopped, &now
	return state, s.save(state)
}

func (s Store) read(state *State, offset int64) (*PollResult, error) {
	data, err := readFrom(s.OutputPath(state.Name), offset)
	if err != nil {
		return nil, err
	}
	return &PollResult{State: state, Offset: offset + int64(len(data)), Data: data}, nil
}

type stopper struct {
	sent bool
}

func (p *stopper) signal(state *State) error {
	if p.sent || state.SupervisorPID == 0 {
		return nil
	}
	if err := terminate(state.SupervisorPID); err != nil {
		return fmt.Errorf("stop the agent: %w", err)
	}
	p.sent = true
	return nil
}

func within(offset, size int64) int64 {
	if offset < 0 {
		return max(size+offset, 0)
	}
	if offset > size {
		return 0
	}
	return offset
}

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(pollInterval):
		return nil
	}
}

func readFrom(path string, offset int64) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- a task's own output file
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, maxPollBytes)
	n, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:n], nil
}

type Supervisor struct {
	Store     Store
	KeepAwake func(ctx context.Context) (func(), error)
	Log       io.Writer
}

func (v Supervisor) Run(ctx context.Context, name string) error {
	state, err := v.Store.Load(name)
	if err != nil {
		return err
	}
	if !state.Active() || state.SupervisorPID != 0 {
		return fmt.Errorf("task %s is not waiting for a supervisor", name)
	}
	state.SupervisorPID, state.SupervisorTick = os.Getpid(), selfStart()
	if err := v.Store.save(state); err != nil {
		return err
	}
	ctx, stopSignals := signal.NotifyContext(ctx, stopSignals...)
	defer stopSignals()

	v.recordBase(ctx, state)
	release := v.keepAwake(ctx, state)
	defer release()
	if err := v.Store.save(state); err != nil {
		return err
	}

	started := time.Now()
	stopBeat := v.Store.beat(ctx, state.Name)
	result := v.agent(ctx, state)
	stopBeat()
	state.AgentSeconds += time.Since(started).Seconds()
	v.settle(state, result)
	return v.Store.save(state)
}

func (v Supervisor) note(format string, args ...any) {
	if v.Log != nil {
		_, _ = fmt.Fprintf(v.Log, time.Now().UTC().Format(time.RFC3339)+" "+format+"\n", args...)
	}
}

func (v Supervisor) keepAwake(ctx context.Context, state *State) func() {
	if v.KeepAwake == nil {
		return func() {}
	}
	release, err := v.KeepAwake(ctx)
	if err != nil {
		v.note("the workspace's idle timer is not held: %v", err)
		return func() {}
	}
	state.KeepsAwake = true
	return release
}

func (v Supervisor) recordBase(ctx context.Context, state *State) {
	if state.BaseTree != "" {
		return
	}
	r := repo{dir: state.Dir}
	if _, err := r.gitDir(ctx); err != nil {
		v.note("no git repository in %s: changes will not be summarised", state.Dir)
		return
	}
	tree, err := r.snapshot(ctx, v.Store.taskDir(state.Name))
	if err != nil {
		v.note("record the starting files: %v", err)
		return
	}
	state.BaseHead, state.BaseTree = r.head(ctx), tree
}

type agentResult struct {
	code     int
	err      error
	stopped  bool
	timedOut bool
	last     string
	tail     string
	message  string
}

func (v Supervisor) agent(ctx context.Context, state *State) agentResult {
	out, err := os.OpenFile(v.Store.OutputPath(state.Name),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, fileMode)
	if err != nil {
		return agentResult{err: err}
	}
	defer func() { _ = out.Close() }()
	writer := newLineWriter(out, maskedValues())

	next := v.plan(state, writer)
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
	result.message = v.finalMessage(state, offset)
	result.last, result.tail = writer.last, string(writer.tail)
	if exit, ok := errors.AsType[*exec.ExitError](waitErr); ok {
		result.code = exit.ExitCode()
	} else if waitErr != nil && !errors.Is(waitErr, exec.ErrWaitDelay) {
		result.err = waitErr
	}
	return result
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
	state.Message = ""
	if result.message != "" {
		state.Message = lastMessageLine(result.message)
	}
	found, asked := parseQuestion(result.message)
	switch {
	case asked && state.Status == StatusDone:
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
