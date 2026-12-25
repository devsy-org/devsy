package compare

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

const (
	TaskVariable      = "DEVSY_TASK"
	CandidateVariable = "DEVSY_CANDIDATE"
	TryVariable       = "DEVSY_TRY"
	AnswerVariable    = "DEVSY_ANSWER"
)

type Preset struct {
	Command   string
	Login     []string
	LoginExit int
	LoginText []string
}

var presets = map[string]Preset{
	"claude": {
		Command: `claude -p "$DEVSY_TASK" --output-format stream-json --verbose --permission-mode auto`,
		Login:   []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"},
		LoginText: []string{
			`"api_error":"no_credential"`,
			"Not logged in",
			"authentication_failed",
		},
	},
	"codex": {
		Command:   `codex exec --json --sandbox workspace-write --skip-git-repo-check "$DEVSY_TASK"`,
		Login:     []string{"CODEX_API_KEY"},
		LoginText: []string{"Not logged in"},
	},
	"gemini": {
		Command:   `gemini -p "$DEVSY_TASK" --output-format stream-json`,
		Login:     []string{"GEMINI_API_KEY"},
		LoginExit: 41,
		LoginText: []string{"Please set an Auth method"},
	},
	"copilot": {
		Command:   `copilot -p "$DEVSY_TASK" --no-ask-user --allow-all-tools --output-format=json`,
		Login:     []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"},
		LoginText: []string{"No authentication information found"},
	},
	"opencode": {
		Command: `opencode run --format json --auto "$DEVSY_TASK"`,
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
	preset, ok := presets[name]
	if !ok {
		return Agent{}, fmt.Errorf(
			"unknown agent %q: use one of %s, or name=command for another",
			name, strings.Join(PresetNames(), ", "))
	}
	return Agent{
		Name: name, Command: preset.Command,
		LoginExit: preset.LoginExit, LoginText: preset.LoginText,
	}, nil
}

func MissingLogin(agent Agent, passEnv []string) []string {
	preset, ok := presets[agent.Name]
	if !ok || len(preset.Login) == 0 || agent.Command != preset.Command {
		return nil
	}
	for _, login := range preset.Login {
		if slices.Contains(passEnv, login) {
			return nil
		}
	}
	return preset.Login
}

func (a Agent) notSignedIn(output string) bool {
	for _, text := range a.LoginText {
		if strings.Contains(output, text) {
			return true
		}
	}
	return false
}

func LoginVariables(agent string) []string {
	return presets[agent].Login
}
