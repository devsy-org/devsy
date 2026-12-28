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
)

const (
	SessionClaude   = "claude"
	SessionCodex    = "codex"
	SessionGemini   = "gemini"
	SessionCopilot  = "copilot"
	SessionOpenCode = "opencode"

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

func (v Supervisor) plan(state *State, out io.Writer) turn {
	first := turn{
		command: state.Command, task: state.Task, prompt: state.Task, input: state.Answer,
	}
	if state.ResumeCommand == "" {
		return first
	}
	first.input = ""
	kept := v.keptSessions(state)
	if state.Turn == 1 {
		first.task = withAskInstruction(state.Task)
		return first
	}
	prompt := state.Answer
	if prompt == "" {
		prompt = continuePrompt
	}
	if id := v.session(state); id != "" && kept {
		return turn{
			command: state.ResumeCommand, task: state.Task, prompt: prompt, session: id,
		}
	}
	v.forgetSession(state)
	_, _ = io.WriteString(out, freshNote)
	task := state.Task
	if state.Answer != "" {
		task = followUp(state.Task, state.Asked, state.Answer)
	}
	first.task = withAskInstruction(task)
	return first
}

func (v Supervisor) keptSessions(state *State) bool {
	path := v.Store.sessionMarker(state)
	_, missing := os.Stat(path)
	if missing != nil && !errors.Is(missing, fs.ErrNotExist) {
		v.note("look for the agent session: %v", missing)
	}
	v.mark(path)
	return missing == nil
}

func (v Supervisor) forgetSession(state *State) {
	if info, err := os.Stat(v.Store.OutputPath(state.Name)); err == nil {
		state.SessionOffset = info.Size()
	}
	state.SessionID = ""
	if err := v.Store.save(state); err != nil {
		v.note("forget the earlier agent session: %v", err)
	}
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
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(s.taskDir(state.Name)))
	name := fmt.Sprintf("%x-%d", hash.Sum64(), state.Created.UnixNano())
	return filepath.Join(home, ".devsy", "agent-sessions", name)
}

func followUp(task, asked, answer string) string {
	if asked != "" {
		asked = "\n\nYou asked:\n" + asked
	}
	return "You worked on this task before, and that conversation is gone. " +
		"Your earlier edits are still in this folder.\n\nThe task:\n" + task + asked +
		"\n\nThe person now replies:\n" + answer
}
