package mcp

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	workspacecmd "github.com/devsy-org/devsy/cmd/workspace"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type setupStatusInput struct {
	Name           string `json:"name"                      jsonschema:"required"`
	RunID          string `json:"run_id"                    jsonschema:"required"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

type setupStatusOutput struct {
	RunID        string   `json:"run_id"`
	CommandState string   `json:"command_state"`
	CaptureState string   `json:"capture_state"`
	Complete     bool     `json:"complete"`
	Passed       bool     `json:"passed"`
	Failed       []string `json:"failed"`
	Unresolved   []string `json:"unresolved"`
}

func setupGate(run *string, seconds int) (cliflags.SetupGate, error) {
	if run == nil && seconds == 0 {
		return cliflags.SetupGate{}, nil
	}
	if run == nil || strings.TrimSpace(*run) == "" || *run == "latest" {
		return cliflags.SetupGate{}, errors.New("an exact setup run ID is required")
	}
	if seconds < 0 || seconds > 300 {
		return cliflags.SetupGate{}, errors.New("setup wait must be between 0 and 300 seconds")
	}
	return cliflags.SetupGate{Run: *run, Timeout: time.Duration(seconds) * time.Second}, nil
}

func registerSetupStatus(s *sdkmcp.Server, g *flags.GlobalFlags) {
	addAgentTool(s, &sdkmcp.Tool{
		Name:        "workspace_setup_status",
		Annotations: readOnlyTool(),
		Description: "Check the exact startup run_id for a saved workspace name. Wait 0 to 300 seconds. " +
			"Only passed=true means that setup completed successfully. Returns invocation IDs without logs.",
	}, func(ctx context.Context, in setupStatusInput) (setupStatusOutput, error) {
		if err := requireField("name", in.Name); err != nil {
			return setupStatusOutput{}, err
		}
		gate, err := setupGate(&in.RunID, in.TimeoutSeconds)
		if err != nil {
			return setupStatusOutput{}, err
		}
		verdict, err := workspacecmd.SetupStatus(ctx, g, in.Name, gate)
		if err != nil {
			return setupStatusOutput{}, err
		}
		return setupStatusOutput{
			RunID:        verdict.RunID,
			CommandState: string(verdict.CommandState),
			CaptureState: string(verdict.CaptureState),
			Complete:     verdict.Complete,
			Passed:       verdict.Passed,
			Failed:       verdict.Failed,
			Unresolved:   verdict.Unresolved,
		}, nil
	})
}
