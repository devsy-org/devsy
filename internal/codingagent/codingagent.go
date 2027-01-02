package codingagent

import (
	"encoding/json"
	"slices"
)

const (
	Claude   = "claude"
	Codex    = "codex"
	Copilot  = "copilot"
	Gemini   = "gemini"
	Grok     = "grok"
	OpenCode = "opencode"
)

type Definition struct {
	Command   string
	Resume    string
	Login     []string
	LoginExit int
	LoginText []string
	SessionID func(*Event) string
	Message   func(*Event, string) string
}

var definitions = map[string]Definition{
	Claude:   claude,
	Codex:    codex,
	Copilot:  copilot,
	Gemini:   gemini,
	Grok:     grok,
	OpenCode: openCode,
}

func Get(name string) (Definition, bool) {
	definition, ok := definitions[name]
	return definition, ok
}

func Names() []string {
	names := make([]string, 0, len(definitions))
	for name := range definitions {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

type Event struct {
	Type      string    `json:"type"`
	Subtype   string    `json:"subtype"`
	SessionID string    `json:"session_id"`
	ThreadID  string    `json:"thread_id"`
	CamelID   string    `json:"sessionID"`
	Data      EventData `json:"data"`
	Result    any       `json:"result"`
	Role      string    `json:"role"`
	Content   any       `json:"content"`
	Item      EventItem `json:"item"`
	Part      EventItem `json:"part"`
}

type EventItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type EventData struct {
	SessionID string `json:"sessionId"`
	Content   any    `json:"content"`
	Text      string `json:"-"`
}

func (d *EventData) UnmarshalJSON(raw []byte) error {
	if json.Unmarshal(raw, &d.Text) == nil {
		return nil
	}
	type fields EventData
	return json.Unmarshal(raw, (*fields)(d))
}
