package devsy

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

type WorkspaceStartupPlanOptions struct {
	Config string
}

type StartupPlan struct {
	Source              string                  `json:"source"`
	HostRequirements    StartupHostRequirements `json:"hostRequirements"`
	Privileged          bool                    `json:"privileged"`
	Capabilities        []string                `json:"capabilities"`
	MountKinds          []string                `json:"mountKinds"`
	Lifecycle           []StartupPlanStep       `json:"lifecycle"`
	WaitFor             string                  `json:"waitFor"`
	OtherAccessDeclared bool                    `json:"otherAccessDeclared"`
}

type StartupHostRequirements struct {
	CPUs    *int64  `json:"cpus,omitempty"`
	Memory  *string `json:"memory,omitempty"`
	Storage *string `json:"storage,omitempty"`
	GPU     *string `json:"gpu,omitempty"`
}

type StartupPlanStep struct {
	Name             string `json:"name"`
	Location         string `json:"location"`
	Declared         bool   `json:"declared"`
	BeforeConnection bool   `json:"beforeConnection"`
}

func (c *Client) WorkspaceStartupPlan(
	ctx context.Context, folder string, opts WorkspaceStartupPlanOptions,
) (*StartupPlan, error) {
	if strings.TrimSpace(folder) == "" {
		return nil, errors.New("a workspace folder is required")
	}
	args := []string{"config", "plan", "--workspace-folder=" + folder}
	if opts.Config != "" {
		args = append(args, "--config="+opts.Config)
	}
	out, err := c.run(ctx, invocation{args: args})
	if err != nil {
		return nil, err
	}
	return parseStartupPlan(out)
}

var errInvalidStartupPlan = errors.New("devsy: invalid workspace startup plan")

var startupPhases = [...]string{
	"initializeCommand", "onCreateCommand", "updateContentCommand",
	"postCreateCommand", "postStartCommand", "postAttachCommand",
}

type startupFields map[string]json.RawMessage

func (fields startupFields) read(targets map[string]any) bool {
	for name, target := range targets {
		if !readStartupField(fields[name], target) {
			return false
		}
	}
	return true
}

func readStartupField(raw json.RawMessage, target any) bool {
	return string(raw) != "null" && json.Unmarshal(raw, target) == nil
}

func parseStartupPlan(out []byte) (*StartupPlan, error) {
	var fields, host startupFields
	var capabilities, mounts []*string
	var steps []startupFields
	var plan StartupPlan
	if json.Unmarshal(out, &fields) != nil || !fields.read(map[string]any{
		"source": &plan.Source, "hostRequirements": &host, "privileged": &plan.Privileged,
		"capabilities": &capabilities, "mountKinds": &mounts, "lifecycle": &steps,
		"waitFor": &plan.WaitFor, "otherAccessDeclared": &plan.OtherAccessDeclared,
	}) {
		return nil, errInvalidStartupPlan
	}
	if !validStartupSource(plan.Source) || !readStartupHost(host, &plan.HostRequirements) ||
		slices.Contains(capabilities, nil) || slices.Contains(mounts, nil) {
		return nil, errInvalidStartupPlan
	}
	plan.Lifecycle = readStartupSteps(steps, plan.WaitFor)
	if plan.Lifecycle == nil {
		return nil, errInvalidStartupPlan
	}
	plan.Capabilities = startupStrings(capabilities)
	plan.MountKinds = startupStrings(mounts)
	return &plan, nil
}

func validStartupSource(source string) bool {
	switch source {
	case "compose", "dockerfile", "image", "unspecified":
		return true
	default:
		return false
	}
}

func readStartupHost(fields startupFields, host *StartupHostRequirements) bool {
	const maxSafeInteger = 1<<53 - 1
	for name, target := range map[string]any{
		"cpus": &host.CPUs, "memory": &host.Memory, "storage": &host.Storage, "gpu": &host.GPU,
	} {
		if raw, present := fields[name]; present && !readStartupField(raw, target) {
			return false
		}
	}
	return host.CPUs == nil || (*host.CPUs >= -maxSafeInteger && *host.CPUs <= maxSafeInteger)
}

func readStartupSteps(fields []startupFields, waitFor string) []StartupPlanStep {
	boundary := slices.Index(startupPhases[:], waitFor)
	if boundary < 0 || len(fields) != len(startupPhases) {
		return nil
	}
	steps := make([]StartupPlanStep, len(fields))
	for i, entry := range fields {
		step := &steps[i]
		if !entry.read(map[string]any{
			"name": &step.Name, "location": &step.Location, "declared": &step.Declared,
			"beforeConnection": &step.BeforeConnection,
		}) || !validStartupStep(*step, i, boundary) {
			return nil
		}
	}
	return steps
}

func validStartupStep(step StartupPlanStep, index, boundary int) bool {
	location := "container"
	if index == 0 {
		location = "host"
	}
	return step.Name == startupPhases[index] && step.Location == location &&
		step.BeforeConnection == (index <= boundary)
}

func startupStrings(values []*string) []string {
	result := make([]string, len(values))
	for i, value := range values {
		result[i] = *value
	}
	return result
}
