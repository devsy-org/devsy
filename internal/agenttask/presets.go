package agenttask

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

type Agent struct {
	Name        string
	Command     string
	WaitingExit int
	LoginExit   int
	LoginText   []string
}

type preset struct {
	command   string
	login     []string
	loginExit int
	loginText []string
}

var presets = map[string]preset{
	"claude": {
		command: `claude -p "$DEVSY_TASK" --output-format stream-json --verbose --permission-mode auto`,
		login:   []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"},
		loginText: []string{
			`"api_error":"no_credential"`,
			"Not logged in",
			"authentication_failed",
		},
	},
	"codex": {
		command:   `codex exec --json --sandbox workspace-write --skip-git-repo-check "$DEVSY_TASK"`,
		login:     []string{"CODEX_API_KEY"},
		loginText: []string{"Not logged in"},
	},
	"gemini": {
		command:   `gemini -p "$DEVSY_TASK" --output-format stream-json`,
		login:     []string{"GEMINI_API_KEY"},
		loginExit: 41,
		loginText: []string{"Please set an Auth method"},
	},
	"copilot": {
		command:   `copilot -p "$DEVSY_TASK" --no-ask-user --allow-all-tools --output-format=json`,
		login:     []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"},
		loginText: []string{"No authentication information found"},
	},
	"opencode": {
		command: `opencode run --format json --auto "$DEVSY_TASK"`,
	},
}

func PresetNames() []string {
	names := make([]string, 0, len(presets))
	for name := range presets {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func ParseAgent(value string) (Agent, error) {
	name, command, custom := strings.Cut(value, "=")
	name = strings.TrimSpace(name)
	if custom {
		return Agent{Name: name, Command: command}, nil
	}
	found, ok := presets[name]
	if !ok {
		return Agent{}, fmt.Errorf(
			"unknown agent %q: use one of %s, or name=command for another",
			name, strings.Join(PresetNames(), ", "))
	}
	return Agent{
		Name: name, Command: found.command,
		LoginExit: found.loginExit, LoginText: found.loginText,
	}, nil
}

func MissingLogin(agent Agent, passEnv []string) []string {
	found, ok := presets[agent.Name]
	if !ok || len(found.login) == 0 || agent.Command != found.command {
		return nil
	}
	for _, login := range found.login {
		if slices.Contains(passEnv, login) {
			return nil
		}
	}
	return found.login
}
