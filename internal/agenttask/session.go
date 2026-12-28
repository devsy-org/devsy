package agenttask

import (
	"bufio"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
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
}

type eventData struct {
	SessionID string `json:"sessionId"`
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

func (v Supervisor) session(state *State) string {
	f, err := os.Open(v.Store.OutputPath(state.Name)) // #nosec G304 -- a task's own output file
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(state.SessionOffset, io.SeekStart); err != nil {
		return ""
	}
	id := ""
	reader := bufio.NewReader(f)
	for {
		line, err := reader.ReadBytes('\n')
		e := &event{}
		if json.Unmarshal(line, e) == nil {
			if found := e.session(state.SessionFormat); found != "" {
				id = found
			}
		}
		if err != nil {
			return id
		}
	}
}

func (v Supervisor) plan(state *State, out io.Writer) turn {
	first := turn{
		command: state.Command, task: state.Task, prompt: state.Task, input: state.Answer,
	}
	if state.ResumeCommand == "" {
		return first
	}
	first.input = ""
	marker := v.Store.sessionMarker(state)
	_, missing := os.Stat(marker)
	v.mark(marker)
	if state.Turn == 1 {
		return first
	}
	prompt := state.Answer
	if prompt == "" {
		prompt = continuePrompt
	}
	if id := v.session(state); id != "" && missing == nil {
		return turn{
			command: state.ResumeCommand, task: state.Task, prompt: prompt, session: id,
		}
	}
	if info, err := os.Stat(v.Store.OutputPath(state.Name)); err == nil {
		state.SessionOffset = info.Size()
	}
	state.SessionID = ""
	_, _ = io.WriteString(out, freshNote)
	if state.Answer != "" {
		first.task = followUp(state.Task, state.Answer)
	}
	return first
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

func followUp(task, answer string) string {
	return "You worked on this task before, and that conversation is gone. " +
		"Your earlier edits are still in this folder.\n\nThe task:\n" + task +
		"\n\nThe person now replies:\n" + answer
}
