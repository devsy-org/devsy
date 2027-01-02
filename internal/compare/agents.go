package compare

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/devsy-org/devsy/internal/agenttask"
)

const (
	TaskVariable      = "DEVSY_TASK"
	CandidateVariable = "DEVSY_CANDIDATE"
	TryVariable       = "DEVSY_TRY"
	AnswerVariable    = "DEVSY_ANSWER"
)

type Preset struct {
	Command   string
	Resume    string
	Session   string
	Login     []string
	LoginExit int
	LoginText []string
}

var presets = map[string]Preset{
	"claude": {
		Command: `claude -p "$DEVSY_TASK" --output-format stream-json --verbose --permission-mode auto`,
		Resume: `claude -p --resume "$DEVSY_SESSION" --output-format stream-json --verbose ` +
			`--permission-mode auto -- "$DEVSY_PROMPT"`,
		Session: agenttask.SessionClaude,
		Login:   []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"},
		LoginText: []string{
			`"api_error":"no_credential"`,
			"Not logged in",
			"authentication_failed",
		},
	},
	"codex": {
		Command: `codex exec --json --sandbox workspace-write --skip-git-repo-check "$DEVSY_TASK"`,
		Resume: `codex exec --json --sandbox workspace-write --skip-git-repo-check ` +
			`resume "$DEVSY_SESSION" -- "$DEVSY_PROMPT"`,
		Session:   agenttask.SessionCodex,
		Login:     []string{"CODEX_API_KEY"},
		LoginText: []string{"Not logged in"},
	},
	"gemini": {
		Command:   `gemini -p "$DEVSY_TASK" --output-format stream-json`,
		Resume:    `gemini --resume "$DEVSY_SESSION" --output-format stream-json --prompt="$DEVSY_PROMPT"`,
		Session:   agenttask.SessionGemini,
		Login:     []string{"GEMINI_API_KEY"},
		LoginExit: 41,
		LoginText: []string{"Please set an Auth method"},
	},
	"copilot": {
		Command: `copilot -p "$DEVSY_TASK" --no-ask-user --allow-all-tools --output-format=json`,
		Resume: `copilot --session-id="$DEVSY_SESSION" --no-ask-user --allow-all-tools ` +
			`--output-format=json --prompt="$DEVSY_PROMPT"`,
		Session:   agenttask.SessionCopilot,
		Login:     []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"},
		LoginText: []string{"No authentication information found"},
	},
	"grok": {
		Command: `grok -p "$DEVSY_TASK" --output-format streaming-json --always-approve`,
		Resume: `grok --resume "$DEVSY_SESSION" --output-format streaming-json --always-approve ` +
			`--single="$DEVSY_PROMPT"`,
		Session:   agenttask.SessionGrok,
		Login:     []string{"XAI_API_KEY"},
		LoginText: []string{"Not signed in. To authenticate"},
	},
	"opencode": {
		Command: `opencode run --format json --auto "$DEVSY_TASK"`,
		Resume:  `opencode run --format json --auto --session "$DEVSY_SESSION" -- "$DEVSY_PROMPT"`,
		Session: agenttask.SessionOpenCode,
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
		Resume: preset.Resume, Session: preset.Session,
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
