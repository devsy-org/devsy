package agenttask

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/internal/codingagent"
	"github.com/devsy-org/devsy/pkg/config"
)

const (
	SessionVariable = "DEVSY_SESSION"
	PromptVariable  = "DEVSY_PROMPT"

	continuePrompt = "Continue the task from where you left off."
	freshNote      = "devsy: the earlier agent session is gone, so the agent starts a new one\n"
)

type turn struct {
	command string
	task    string
	prompt  string
	session string
	input   string
}

func (s Store) events(name string, offset int64, each func(*codingagent.Event)) {
	f, err := os.Open(s.OutputPath(name)) // #nosec G304 -- a task's own output file
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return
	}
	reader := bufio.NewReader(f)
	for {
		line, err := reader.ReadBytes('\n')
		e := &codingagent.Event{}
		if json.Unmarshal(line, e) == nil {
			each(e)
		}
		if err != nil {
			return
		}
	}
}

func (v Supervisor) session(state *State) string {
	id := ""
	agent, ok := codingagent.Get(state.SessionFormat)
	if !ok {
		return id
	}
	v.Store.events(state.Name, state.SessionOffset, func(e *codingagent.Event) {
		if found := agent.SessionID(e); found != "" {
			id = found
		}
	})
	return id
}

func (v Supervisor) finalMessage(state *State, offset int64) string {
	agent, ok := codingagent.Get(state.SessionFormat)
	if !ok {
		return ""
	}
	message := ""
	v.Store.events(
		state.Name,
		offset,
		func(e *codingagent.Event) { message = agent.Message(e, message) },
	)
	return message
}

func (v Supervisor) plan(state *State, out io.Writer) (turn, error) {
	first := turn{
		command: state.Command, task: state.Task, prompt: state.Task, input: state.Answer,
	}
	if state.ResumeCommand == "" {
		return first, nil
	}
	first.input = ""
	marker := v.Store.sessionMarker(state)
	if state.Turn == 1 {
		v.mark(marker)
		first.task = withAskInstruction(state.Task)
		return first, nil
	}
	if v.keptSessions(marker) {
		if id := v.session(state); id != "" {
			return resumeTurn(state, id), nil
		}
	}
	if err := v.forgetSession(state); err != nil {
		return turn{}, fmt.Errorf("forget the earlier agent session: %w", err)
	}
	v.mark(marker)
	_, _ = io.WriteString(out, freshNote)
	task := state.Task
	if state.Answer != "" {
		task = followUp(state.Task, state.Asked, state.Answer)
	}
	first.task = withAskInstruction(task)
	return first, nil
}

func resumeTurn(state *State, id string) turn {
	prompt := state.Answer
	if prompt == "" {
		prompt = continuePrompt
	}
	return turn{
		command: state.ResumeCommand, task: state.Task, prompt: prompt, session: id,
	}
}

func (v Supervisor) keptSessions(path string) bool {
	_, err := os.Stat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		v.note("look for the agent session: %v", err)
	}
	return err == nil
}

func (v Supervisor) forgetSession(state *State) error {
	info, err := os.Stat(v.Store.OutputPath(state.Name))
	if err != nil {
		return err
	}
	state.SessionID, state.SessionOffset = "", info.Size()
	return v.Store.save(state)
}

func (v Supervisor) mark(path string) {
	err := os.MkdirAll(filepath.Dir(path), dirMode)
	if err == nil {
		err = os.WriteFile(path, nil, fileMode)
	}
	if err != nil {
		v.note("remember the agent session: %v", err)
	}
}

func (s Store) sessionMarker(state *State) string {
	home := os.Getenv(config.EnvHome)
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			userHome = os.TempDir()
		}
		home = filepath.Join(userHome, ".devsy")
	}
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(s.taskDir(state.Name)))
	name := fmt.Sprintf("%x-%d", hash.Sum64(), state.Created.UnixNano())
	return filepath.Join(home, "agent-sessions", name)
}

func followUp(task, asked, answer string) string {
	if asked != "" {
		asked = "\n\nYou asked:\n" + asked
	}
	return "You worked on this task before, and that conversation is gone. " +
		"Your earlier edits are still in this folder.\n\nThe task:\n" + task + asked +
		"\n\nThe person now replies:\n" + answer
}
