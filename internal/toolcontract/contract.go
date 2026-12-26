package toolcontract

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"
)

//go:embed contract.yaml
var source []byte

type Contract struct {
	Since           string                       `json:"since"`
	GlobalFlags     map[string]string            `json:"globalFlags"`
	Commands        map[string]map[string]string `json:"commands"`
	ExitCodes       map[string]int               `json:"exitCodes"`
	ErrorExitCodes  map[string]int               `json:"errorExitCodes"`
	ErrorCodes      []string                     `json:"errorCodes"`
	WorkspaceStates []string                     `json:"workspaceStates"`
	AgentTaskStates []string                     `json:"agentTaskStates"`
	MCPTools        map[string]ToolInput         `json:"mcpTools"`
	SSHHostSuffix   string                       `json:"sshHostSuffix"`
	Outputs         map[string]map[string]string `json:"outputs"`
}

type ToolInput struct {
	Required []string `json:"required"`
	Optional []string `json:"optional"`
}

type Flag struct {
	Type    string
	Default string
}

func Load() (Contract, error) {
	var contract Contract
	if err := yaml.UnmarshalStrict(source, &contract); err != nil {
		return Contract{}, fmt.Errorf("read tool contract: %w", err)
	}
	return contract, nil
}

func ParseFlag(spec string) (Flag, error) {
	kind, quoted, _ := strings.Cut(spec, " ")
	value, err := strconv.Unquote(quoted)
	if err != nil {
		return Flag{}, fmt.Errorf("flag %q: want TYPE \"DEFAULT\": %w", spec, err)
	}
	return Flag{Type: kind, Default: value}, nil
}
