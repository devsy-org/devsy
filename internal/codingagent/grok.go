package codingagent

var grok = Definition{
	Command: `grok -p "$DEVSY_TASK" --output-format streaming-json --always-approve`,
	Resume: `grok --resume "$DEVSY_SESSION" --output-format streaming-json --always-approve ` +
		`--single="$DEVSY_PROMPT"`,
	Login:     []string{"XAI_API_KEY"},
	LoginText: []string{"Not signed in. To authenticate"},
	SessionID: func(e *Event) string {
		if e.Type != "end" {
			return ""
		}
		return e.CamelID
	},
	Message: func(e *Event, message string) string {
		switch e.Type {
		case "tool_call":
			return ""
		case "text":
			return message + e.Data.Text
		}
		return message
	},
}
