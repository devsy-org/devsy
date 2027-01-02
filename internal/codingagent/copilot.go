package codingagent

var copilot = Definition{
	Command: `copilot -p "$DEVSY_TASK" --no-ask-user --allow-all-tools --output-format=json`,
	Resume: `copilot --session-id="$DEVSY_SESSION" --no-ask-user --allow-all-tools ` +
		`--output-format=json --prompt="$DEVSY_PROMPT"`,
	Login:     []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"},
	LoginText: []string{"No authentication information found"},
	SessionID: func(e *Event) string {
		if e.Type != "session.start" {
			return ""
		}
		return e.Data.SessionID
	},
	Message: func(e *Event, message string) string {
		content, _ := e.Data.Content.(string)
		if e.Type != "assistant.message" || content == "" {
			return message
		}
		return content
	},
}
