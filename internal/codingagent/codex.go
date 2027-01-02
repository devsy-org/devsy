package codingagent

var codex = Definition{
	Command: `codex exec --json --sandbox workspace-write --skip-git-repo-check "$DEVSY_TASK"`,
	Resume: `codex exec --json --sandbox workspace-write --skip-git-repo-check ` +
		`resume "$DEVSY_SESSION" -- "$DEVSY_PROMPT"`,
	Login:     []string{"CODEX_API_KEY"},
	LoginText: []string{"Not logged in"},
	SessionID: func(e *Event) string {
		if e.Type != "thread.started" {
			return ""
		}
		return e.ThreadID
	},
	Message: func(e *Event, message string) string {
		if e.Type != "item.completed" || e.Item.Type != "agent_message" {
			return message
		}
		return e.Item.Text
	},
}
