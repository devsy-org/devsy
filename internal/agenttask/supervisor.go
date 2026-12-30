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

func (s Store) ContinueGuarded(ctx context.Context, request Request) (*State, error) {
	if request.QuestionID == "" {
		return nil, errors.New("a question ID is required")
	}
	return s.Continue(ctx, request)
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
		if state.Status == StatusInterrupted || state.Status == StatusWaiting {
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
			return nil, stillWorking(other.Name)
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
	if err := s.resumable(state, request); err != nil {
		return nil, err
	}
	if state.Status == StatusNoLogin && state.SessionID == "" {
		state.SessionOffset = state.OutputBytes
	}
	state.prepareAnswer(request.Answer)
	state.Status, state.Turn = StatusRunning, state.Turn+1
	state.Error, state.Message = "", ""
	state.ExitCode, state.Finished, state.Discarded = nil, nil, false
	state.Kept, state.KeptBranch, state.KeptCommit = false, "", ""
	state.SupervisorPID, state.SupervisorTick = 0, ""
	state.Started = time.Now().UTC()
	return state, s.save(state)
}

func (s *State) prepareAnswer(answer string) {
	if s.Status == StatusWaiting || s.Status == StatusDone {
		s.Asked, s.Answer = s.Question, ""
	}
	if answer != "" {
		s.Answer = answer
	}
	s.Question, s.QuestionID, s.Options = "", "", nil
}

func (s Store) resumable(state *State, request Request) error {
	switch {
	case state.Active():
		return fmt.Errorf("task %s is still running", state.Name)
	case request.QuestionID != "" && request.QuestionID != state.QuestionID:
		return fmt.Errorf(
			"task %s is no longer asking question %s", state.Name, request.QuestionID)
	case state.Status == StatusWaiting && strings.TrimSpace(request.Answer) == "":
		return fmt.Errorf("task %s is waiting for your answer; answer it or stop it", state.Name)
	}
	return s.folderFree()
}

func (s Store) folderFree() error {
	all, err := s.List()
	if err != nil {
		return err
	}
	for _, other := range all {
		if other.Active() {
			return stillWorking(other.Name)
		}
	}
	return nil
}

func stillWorking(name string) error {
	return fmt.Errorf("task %s is still working in this folder; wait for it or stop it first", name)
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
	if err != nil {
		return nil, err
	}
	switch state.Status {
	case StatusInterrupted:
		now := time.Now().UTC()
		state.Status, state.Finished = StatusStopped, &now
	case StatusWaiting:
		withdrawQuestion(state)
	default:
		return state, nil
	}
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
