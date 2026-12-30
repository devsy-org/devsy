package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	setupLogsTimeout    = 30 * time.Second
	setupLogsMaxPages   = 64
	setupOutputDefault  = 4 * 1024
	setupOutputMaxBytes = 64 * 1024
)

type setupLogsInput struct {
	Name     string `json:"name"                jsonschema:"required"`
	RunID    string `json:"run_id,omitempty"`
	Hook     string `json:"hook,omitempty"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

type setupStep struct {
	Step      string `json:"step"`
	Key       string `json:"key,omitempty"`
	State     string `json:"state"`
	ExitCode  *int   `json:"exit_code,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Output    string `json:"output,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type setupLogsOutput struct {
	RunID        string      `json:"run_id"`
	CommandState string      `json:"command_state"`
	Done         bool        `json:"done"`
	Failed       bool        `json:"failed"`
	Incomplete   bool        `json:"incomplete,omitempty"`
	Steps        []setupStep `json:"steps"`
}

func registerSetupLogsTool(s *sdkmcp.Server, g *flags.GlobalFlags) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "workspace_setup_logs",
		Annotations: readOnlyTool(),
		Description: "Get the result and output of each build and lifecycle step from the " +
			"latest create or start of a workspace, or select an exact run with 'run_id'. " +
			"postCreateCommand and later hooks can still be running, or have failed, " +
			"after create returns success: poll until 'done' is true and check 'failed'. " +
			"If 'incomplete' is true, a result without failures is not proof of success. " +
			"'hook' selects one step such as postCreateCommand; 'max_bytes' is the newest " +
			"output kept per step, default 4096.",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in setupLogsInput,
	) (*sdkmcp.CallToolResult, any, error) {
		out, err := handleSetupLogs(ctx, g, in)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return nil, out, nil
	}))
}

func setupLogsArgs(g *flags.GlobalFlags, in setupLogsInput, after string) []string {
	args := []string{"workspace", "logs", in.Name}
	for _, flag := range []struct{ name, value string }{
		{names.Source, "setup"},
		{names.ResultFormat, "json"},
		{names.Context, g.Context},
		{names.Owner, string(g.Owner)},
		{"run", in.RunID},
		{"hook", in.Hook},
		{"after", after},
	} {
		if flag.value != "" {
			args = append(args, names.Flag(flag.name)+"="+flag.value)
		}
	}
	return args
}

func handleSetupLogs(
	ctx context.Context, g *flags.GlobalFlags, in setupLogsInput,
) (setupLogsOutput, error) {
	if err := requireField("name", in.Name); err != nil {
		return setupLogsOutput{}, err
	}
	if strings.HasPrefix(in.Name, "-") {
		return setupLogsOutput{}, errors.New("name must not start with '-'")
	}
	if in.RunID == "latest" {
		return setupLogsOutput{}, errors.New("run_id must be an exact run ID")
	}
	executable, err := os.Executable()
	if err != nil {
		return setupLogsOutput{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, setupLogsTimeout)
	defer cancel()

	return collectSetupLogs(
		in,
		func(selected setupLogsInput, after string) (*workspacelogs.ReadResponse, error) {
			return readSetupPage(ctx, executable, setupLogsArgs(g, selected, after))
		},
	)
}

func collectSetupLogs(
	in setupLogsInput,
	read func(setupLogsInput, string) (*workspacelogs.ReadResponse, error),
) (setupLogsOutput, error) {
	steps := newSetupSteps(in.MaxBytes)
	after := ""
	for range setupLogsMaxPages {
		page, err := read(in, after)
		if err != nil {
			return setupLogsOutput{}, err
		}
		if page.Run.RunID == "" || in.RunID != "" && in.RunID != page.Run.RunID {
			return setupLogsOutput{}, fmt.Errorf(
				"setup logs returned unexpected run ID %q",
				page.Run.RunID,
			)
		}
		in.RunID = page.Run.RunID
		steps.add(page)
		if !page.HasMore {
			return steps.result(), nil
		}
		after = page.NextCursor
	}
	steps.incomplete = true
	return steps.result(), nil
}

func readSetupPage(
	ctx context.Context, executable string, args []string,
) (*workspacelogs.ReadResponse, error) {
	stdout := NewBoundedBuffer(2 * workspacelogs.MaxPageBytes)
	stderr := NewBoundedBuffer(taskLogDefaultCap)
	cmd := exec.CommandContext(ctx, executable, args...) // #nosec G204 -- own binary, flag values
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("read setup logs: %w: %s",
			err, strings.TrimSpace(stdout.String()+stderr.String()))
	}
	return decodeSetupPage(strings.NewReader(stdout.String()))
}

func decodeSetupPage(r io.Reader) (*workspacelogs.ReadResponse, error) {
	var page workspacelogs.ReadResponse
	if err := json.NewDecoder(r).Decode(&page); err != nil {
		return nil, fmt.Errorf("decode setup logs: %w", err)
	}
	return &page, nil
}

type setupSteps struct {
	limit      int
	order      []string
	byID       map[string]*setupStep
	run        workspacelogs.RunSummary
	incomplete bool
	active     bool
}

func newSetupSteps(maxBytes int) *setupSteps {
	if maxBytes <= 0 {
		maxBytes = setupOutputDefault
	}
	return &setupSteps{
		limit: min(maxBytes, setupOutputMaxBytes),
		byID:  map[string]*setupStep{},
	}
}

func (s *setupSteps) add(page *workspacelogs.ReadResponse) {
	s.run = page.Run
	s.incomplete = !page.Complete
	s.active = page.Active
	for i := range page.Records {
		rec := &page.Records[i]
		switch rec.Kind {
		case workspacelogs.KindInvocation:
			s.transition(rec)
		case workspacelogs.KindOutput:
			s.output(rec)
		case workspacelogs.KindProducer, workspacelogs.KindCapture:
		}
	}
}

func (s *setupSteps) step(id string) *setupStep {
	if step, ok := s.byID[id]; ok {
		return step
	}
	step := &setupStep{}
	s.byID[id] = step
	s.order = append(s.order, id)
	return step
}

func (s *setupSteps) transition(rec *workspacelogs.Record) {
	step := s.step(rec.InvocationID)
	if rec.Hook != "" {
		step.Step = rec.Hook
	} else if step.Step == "" {
		step.Step = rec.Phase
	}
	if rec.HookKey != "" {
		step.Key = rec.HookKey
	}
	step.State, step.Reason = string(rec.State), rec.Reason
	if rec.ExitCode != nil {
		step.ExitCode = rec.ExitCode
	}
}

func (s *setupSteps) output(rec *workspacelogs.Record) {
	step := s.step(rec.InvocationID)
	step.Output += rec.Text
	if excess := len(step.Output) - s.limit; excess > 0 {
		step.Output = strings.ToValidUTF8(step.Output[excess:], "")
		step.Truncated = true
	}
	step.Truncated = step.Truncated || rec.Elided
}

func (s *setupSteps) result() setupLogsOutput {
	out := s.commandResult()
	for _, id := range s.order {
		step := *s.byID[id]
		if step.State == string(workspacelogs.InvocationSkipped) && step.Output == "" {
			continue
		}
		if !s.active && unfinishedState(step.State) {
			step.State = string(workspacelogs.InvocationUnknown)
		}
		out.Failed = out.Failed || unsuccessfulState(step.State)
		out.Steps = append(out.Steps, step)
	}
	return out
}

func (s *setupSteps) commandResult() setupLogsOutput {
	state := s.run.CommandState
	finished := state != workspacelogs.CommandPending && state != workspacelogs.CommandRunning

	return setupLogsOutput{
		RunID:        s.run.RunID,
		CommandState: string(state),
		Done:         finished && !s.active,
		Failed: state == workspacelogs.CommandFailed ||
			state == workspacelogs.CommandCanceled,
		Incomplete: s.incomplete,
		Steps:      []setupStep{},
	}
}

func unfinishedState(state string) bool {
	switch workspacelogs.InvocationState(state) {
	case workspacelogs.InvocationPending,
		workspacelogs.InvocationDeferred,
		workspacelogs.InvocationRunning:
		return true
	default:
		return false
	}
}

func unsuccessfulState(state string) bool {
	switch workspacelogs.InvocationState(state) {
	case workspacelogs.InvocationFailed,
		workspacelogs.InvocationCanceled,
		workspacelogs.InvocationUnknown:
		return true
	default:
		return false
	}
}
