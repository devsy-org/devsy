package codingagent

var claude = Definition{
	Command: `claude -p "$DEVSY_TASK" --output-format stream-json --verbose --permission-mode auto`,
	Resume: `claude -p --resume "$DEVSY_SESSION" --output-format stream-json --verbose ` +
		`--permission-mode auto -- "$DEVSY_PROMPT"`,
	Login: []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"},
	LoginText: []string{
		`"api_error":"no_credential"`,
		"Not logged in",
		"authentication_failed",
	},
	SessionID: func(e *Event) string {
		if e.Type != "system" || e.Subtype != "init" {
			return ""
		}
		return e.SessionID
	},
	Message: func(e *Event, message string) string {
		if e.Type != "result" {
			return message
		}
		result, _ := e.Result.(string)
		return result
	},
}
