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

	"github.com/devsy-org/devsy/pkg/config"
)

const (
	SessionClaude   = "claude"
	SessionCodex    = "codex"
	SessionGemini   = "gemini"
	SessionCopilot  = "copilot"
	SessionOpenCode = "opencode"
	SessionGrok     = "grok"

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

type event struct {
	Type      string    `json:"type"`
	Subtype   string    `json:"subtype"`
	SessionID string    `json:"session_id"`
	ThreadID  string    `json:"thread_id"`
	OpenCode  string    `json:"sessionID"`
	Data      eventData `json:"data"`
	Result    any       `json:"result"`
	Role      string    `json:"role"`
	Content   any       `json:"content"`
	Item      eventItem `json:"item"`
	Part      eventItem `json:"part"`
}

type eventItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type eventData struct {
	SessionID string `json:"sessionId"`
	Content   any    `json:"content"`
	Text      string `json:"-"`
}

func (d *eventData) UnmarshalJSON(raw []byte) error {
	if json.Unmarshal(raw, &d.Text) == nil {
		return nil
	}
	type fields eventData
	return json.Unmarshal(raw, (*fields)(d))
}

type sessionEvent struct {
	kind    string
	subtype string
	id      func(*event) string
}

var sessionEvents = map[string]sessionEvent{
	SessionClaude: {
		kind: "system", subtype: "init",
		id: func(e *event) string { return e.SessionID },
	},
	SessionCodex: {
		kind: "thread.started",
		id:   func(e *event) string { return e.ThreadID },
	},
	SessionGemini: {
		kind: "init",
		id:   func(e *event) string { return e.SessionID },
	},
	SessionCopilot: {
		kind: "session.start",
		id:   func(e *event) string { return e.Data.SessionID },
	},
	SessionOpenCode: {
		id: func(e *event) string { return e.OpenCode },
	},
	SessionGrok: {
		kind: "end",
		id:   func(e *event) string { return e.OpenCode },
	},
}

func (e *event) session(format string) string {
	want, ok := sessionEvents[format]
	if !ok || want.kind != "" && (e.Type != want.kind || e.Subtype != want.subtype) {
		return ""
	}
	return want.id(e)
}

func (s Store) events(name string, offset int64, each func(*event)) {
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
		e := &event{}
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
	v.Store.events(state.Name, state.SessionOffset, func(e *event) {
		if found := e.session(state.SessionFormat); found != "" {
			id = found
		}
	})
	return id
}

var messageReaders = map[string]func(*event, string) string{
	SessionClaude: func(e *event, message string) string {
		if e.Type != "result" {
			return message
		}
		result, _ := e.Result.(string)
		return result
	},
	SessionCodex: func(e *event, message string) string {
		if e.Type != "item.completed" || e.Item.Type != "agent_message" {
			return message
		}
		return e.Item.Text
	},
	SessionGemini: func(e *event, message string) string {
		switch {
		case e.Type == "message" && e.Role == "assistant":
			content, _ := e.Content.(string)
			return message + content
		case e.Type == "message" || e.Type == "tool_use" || e.Type == "tool_result":
			return ""
		}
		return message
	},
	SessionCopilot: func(e *event, message string) string {
		content, _ := e.Data.Content.(string)
		if e.Type != "assistant.message" || content == "" {
			return message
		}
		return content
	},
	SessionOpenCode: func(e *event, message string) string {
		switch e.Type {
		case "step_start":
			return ""
		case "text":
			return message + e.Part.Text
		}
		return message
	},
	SessionGrok: func(e *event, message string) string {
		switch e.Type {
		case "tool_call":
			return ""
		case "text":
			return message + e.Data.Text
		}
		return message
	},
}

func (v Supervisor) finalMessage(state *State, offset int64) string {
	read, ok := messageReaders[state.SessionFormat]
	if !ok {
		return ""
	}
	message := ""
	v.Store.events(state.Name, offset, func(e *event) { message = read(e, message) })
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
