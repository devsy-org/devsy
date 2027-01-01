package clihelp

import "slices"

const (
	statusCommand = "status"
	stopCommand   = "stop"
)

type commandGroup struct {
	title string
	names []string
}

var helpGroups = map[string][]commandGroup{
	"devsy": {
		{"REVIEW AND VERIFY", []string{"agent", "branch", "inbox", "repos", "reproduce"}},
		{"WORKSPACES AND TOOLS", []string{"ci", "container", "pool", "snapshot", "workspace"}},
		{"CONFIGURATION", []string{"config", "context", "env", "feature", "ide", "template"}},
		{"ADMINISTRATION", []string{
			"certificate", "completion", "gateway", "login", "logout", "machine", "mcp", "migrate",
			"provider", "secret", "support", "trust", "update",
		}},
	},
	"devsy workspace": {
		{"START AND OPEN", []string{"build", "exec", "fork", "ssh", "up"}},
		{"INSPECT AND DIAGNOSE", []string{
			"describe", "events", "list", "logs", "setup-status", statusCommand,
			"troubleshoot", "watch",
		}},
		{"MANAGE WORKSPACES", []string{
			"delete", "edit", "expire", "limit", "move", "operation", "prune",
			"rename", "set-ide", stopCommand,
		}},
	},
	"devsy agent": {
		{"START WORK", []string{"compare", "run", "start"}},
		{
			"MONITOR AND STEER",
			[]string{"answer", "logs", "resume", statusCommand, stopCommand, "wait"},
		},
		{"REVIEW AND VERIFY", []string{"bundle", "diff", "discard", "keep", "review", "verify"}},
	},
	"devsy agent compare": {
		{"RUN AND MONITOR", []string{"answer", "run", statusCommand, stopCommand}},
		{"REVIEW CANDIDATES", []string{"check", "diff", "export", "keep", "matrix"}},
		{"MANAGE COMPARISONS", []string{"delete", "remap-provider"}},
	},
}

func commandGroupIndex(groups []commandGroup, name string) int {
	for i, group := range groups {
		if slices.Contains(group.names, name) {
			return i
		}
	}
	return len(groups)
}
