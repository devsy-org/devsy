package codingagent

var openCode = Definition{
	Command: `opencode run --format json --auto "$DEVSY_TASK"`,
	Resume:  `opencode run --format json --auto --session "$DEVSY_SESSION" -- "$DEVSY_PROMPT"`,
	SessionID: func(e *Event) string {
		return e.CamelID
	},
	Message: func(e *Event, message string) string {
		switch e.Type {
		case "step_start":
			return ""
		case "text":
			return message + e.Part.Text
		}
		return message
	},
}
