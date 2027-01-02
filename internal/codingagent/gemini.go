package codingagent

var gemini = Definition{
	Command:   `gemini -p "$DEVSY_TASK" --output-format stream-json`,
	Resume:    `gemini --resume "$DEVSY_SESSION" --output-format stream-json --prompt="$DEVSY_PROMPT"`,
	Login:     []string{"GEMINI_API_KEY"},
	LoginExit: 41,
	LoginText: []string{"Please set an Auth method"},
	SessionID: func(e *Event) string {
		if e.Type != "init" {
			return ""
		}
		return e.SessionID
	},
	Message: func(e *Event, message string) string {
		switch {
		case e.Type == "message" && e.Role == "assistant":
			content, _ := e.Content.(string)
			return message + content
		case e.Type == "message" || e.Type == "tool_use" || e.Type == "tool_result":
			return ""
		}
		return message
	},
}
