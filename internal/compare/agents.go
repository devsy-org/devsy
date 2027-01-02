package compare

import (
	"fmt"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/codingagent"
)

const (
	TaskVariable      = "DEVSY_TASK"
	CandidateVariable = "DEVSY_CANDIDATE"
	TryVariable       = "DEVSY_TRY"
	AnswerVariable    = "DEVSY_ANSWER"
)

func ParseAgent(value string) (Agent, error) {
	name, command, custom := strings.Cut(value, "=")
	name = strings.TrimSpace(name)
	if custom {
		return Agent{Name: name, Command: command}, nil
	}
	preset, ok := codingagent.Get(name)
	if !ok {
		return Agent{}, fmt.Errorf(
			"unknown agent %q: use one of %s, or name=command for another",
			name, strings.Join(codingagent.Names(), ", "))
	}
	return Agent{
		Name: name, Command: preset.Command,
		Resume: preset.Resume, Session: name,
		LoginExit: preset.LoginExit, LoginText: preset.LoginText,
	}, nil
}

func MissingLogin(agent Agent, passEnv []string) []string {
	preset, ok := codingagent.Get(agent.Name)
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
	preset, _ := codingagent.Get(agent)
	return preset.Login
}
