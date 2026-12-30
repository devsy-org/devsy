package agenttask

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	Protocol        = 1
	GuardedContinue = "continue-guarded"

	TaskVariable   = "DEVSY_TASK"
	AnswerVariable = "DEVSY_ANSWER"
	TurnVariable   = "DEVSY_TURN"
	NameVariable   = "DEVSY_AGENT_TASK"
	RootVariable   = "DEVSY_AGENT_TASKS_DIR"
	maskVariable   = "DEVSY_AGENT_TASK_MASK"

	stateFile      = "state.json"
	outputFile     = "output.log"
	supervisorFile = "supervisor.log"
	lockFile       = ".lock"
	dirMode        = 0o700
	fileMode       = 0o600

	startingGrace = 30 * time.Second
	lastLineBytes = 4096
	maxLineRunes  = 300
)

type Status string

const (
	StatusRunning     Status = "running"
	StatusWaiting     Status = "waiting"
	StatusDone        Status = "done"
	StatusFailed      Status = "failed"
	StatusNoLogin     Status = "no_login"
	StatusStopped     Status = "stopped"
	StatusInterrupted Status = "interrupted"
)

var (
	namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

	ErrNotFound = errors.New("no such agent task")
)

type Request struct {
	Name           string   `json:"name"`
	Agent          string   `json:"agent,omitempty"`
	Task           string   `json:"task,omitempty"`
	Command        string   `json:"command,omitempty"`
	ResumeCommand  string   `json:"resumeCommand,omitempty"`
	SessionFormat  string   `json:"sessionFormat,omitempty"`
	Env            []string `json:"env,omitempty"`
	WaitingExit    int      `json:"waitingExit,omitempty"`
	LoginExit      int      `json:"loginExit,omitempty"`
	LoginText      []string `json:"loginText,omitempty"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
	Answer         string   `json:"answer,omitempty"`
	QuestionID     string   `json:"questionId,omitempty"`
	Replace        bool     `json:"replace,omitempty"`
}

type State struct {
	Protocol       int        `json:"protocol"`
	Name           string     `json:"name"`
	Agent          string     `json:"agent,omitempty"`
	Task           string     `json:"task"`
	Command        string     `json:"command"`
	ResumeCommand  string     `json:"resumeCommand,omitempty"`
	SessionFormat  string     `json:"sessionFormat,omitempty"`
	SessionID      string     `json:"sessionId,omitempty"`
	SessionOffset  int64      `json:"sessionOffset,omitempty"`
	Dir            string     `json:"dir"`
	Status         Status     `json:"status"`
	Turn           int        `json:"turn"`
	Answer         string     `json:"answer,omitempty"`
	Question       string     `json:"question,omitempty"`
	QuestionID     string     `json:"questionId,omitempty"`
	Options        []string   `json:"options,omitempty"`
	Asked          string     `json:"asked,omitempty"`
	Message        string     `json:"message,omitempty"`
	LastOutput     string     `json:"lastOutput,omitempty"`
	Error          string     `json:"error,omitempty"`
	ExitCode       *int       `json:"exitCode,omitempty"`
	Created        time.Time  `json:"created"`
	Started        time.Time  `json:"started"`
	Updated        time.Time  `json:"updated"`
	Finished       *time.Time `json:"finished,omitempty"`
	AgentSeconds   float64    `json:"agentSeconds,omitempty"`
	OutputBytes    int64      `json:"outputBytes"`
	BaseHead       string     `json:"baseHead,omitempty"`
	BaseTree       string     `json:"baseTree,omitempty"`
	Files          int        `json:"files"`
	Added          int        `json:"added"`
	Removed        int        `json:"removed"`
	Discarded      bool       `json:"discarded,omitempty"`
	Kept           bool       `json:"kept,omitempty"`
	KeptBranch     string     `json:"keptBranch,omitempty"`
	KeptCommit     string     `json:"keptCommit,omitempty"`
	KeepsAwake     bool       `json:"keepsAwake"`
	WaitingExit    int        `json:"waitingExit,omitempty"`
	LoginExit      int        `json:"loginExit,omitempty"`
	LoginText      []string   `json:"loginText,omitempty"`
	TimeoutSeconds int        `json:"timeoutSeconds,omitempty"`
	SupervisorPID  int        `json:"supervisorPid,omitempty"`
	SupervisorTick string     `json:"supervisorStart,omitempty"`
}

func (s *State) Active() bool { return s.Status == StatusRunning }

type Store struct {
	Root string
	Dir  string
}

func ValidName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf(
			"invalid task name %q: use lowercase letters, digits and dashes, at most 40",
			name,
		)
	}
	return nil
}

func (s Store) OutputPath(name string) string { return filepath.Join(s.taskDir(name), outputFile) }

func (s Store) Load(name string) (*State, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(s.taskDir(name), stateFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if err != nil {
		return nil, err
	}
	state := &State{}
	if err := json.Unmarshal(raw, state); err != nil {
		return nil, fmt.Errorf("read task %s: %w", name, err)
	}
	if state.Status == StatusWaiting && state.QuestionID == "" {
		state.QuestionID = questionID(state)
	}
	return state, nil
}

func (s Store) Observe(name string) (*State, error) {
	state, err := s.Load(name)
	if err != nil {
		return nil, err
	}
	s.observe(state)
	return state, nil
}

func (s Store) List() ([]*State, error) {
	entries, err := os.ReadDir(s.Root)
	if errors.Is(err, os.ErrNotExist) {
		return []*State{}, nil
	}
	if err != nil {
		return nil, err
	}
	states := []*State{}
	for _, entry := range entries {
		if !entry.IsDir() || ValidName(entry.Name()) != nil {
			continue
		}
		state, err := s.Observe(entry.Name())
		if err != nil {
			continue
		}
		states = append(states, state)
	}
	sort.Slice(states, func(i, j int) bool { return states[i].Started.After(states[j].Started) })
	return states, nil
}

func (s Store) Latest() (*State, error) {
	states, err := s.List()
	if err != nil {
		return nil, err
	}
	if len(states) == 0 {
		return nil, fmt.Errorf("%w: none was started in this workspace", ErrNotFound)
	}
	return states[0], nil
}

func (s Store) Resolve(name string) (*State, error) {
	if name == "" {
		return s.Latest()
	}
	return s.Observe(name)
}

func (s Store) taskDir(name string) string { return filepath.Join(s.Root, name) }

func (s Store) observe(state *State) {
	if info, err := os.Stat(s.OutputPath(state.Name)); err == nil {
		state.OutputBytes = info.Size()
	}
	state.LastOutput = lastLine(s.OutputPath(state.Name))
	if state.Status != StatusRunning {
		if state.Message != "" {
			state.LastOutput = state.Message
		}
		return
	}
	if state.SupervisorPID == 0 {
		if time.Since(state.Updated) < startingGrace {
			return
		}
	} else if processStart(state.SupervisorPID) == state.SupervisorTick {
		return
	}
	state.Status = StatusInterrupted
	state.KeepsAwake = false
	state.Error = "the workspace stopped or restarted while the agent was working; " +
		"its edits so far are still in the folder"
}

func (s Store) save(state *State) error {
	state.Protocol = Protocol
	state.Updated = time.Now().UTC()
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	dir := s.taskDir(state.Name)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, stateFile+".*")
	if err != nil {
		return err
	}
	_, writeErr := tmp.Write(raw)
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, stateFile))
}

func lastLine(path string) string {
	f, err := os.Open(path) // #nosec G304 -- a task's own output file
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	start := max(info.Size()-lastLineBytes, 0)
	buf := make([]byte, info.Size()-start)
	if _, err := f.ReadAt(buf, start); err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(buf), "\r\n \t"), "\n")
	return clip(strings.TrimSpace(lines[len(lines)-1]))
}

func clip(line string) string {
	runes := []rune(strings.ToValidUTF8(line, "?"))
	if len(runes) > maxLineRunes {
		return string(runes[:maxLineRunes]) + "…"
	}
	return string(runes)
}
