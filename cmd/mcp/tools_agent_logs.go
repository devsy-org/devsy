package mcp

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	agentcmd "github.com/devsy-org/devsy/cmd/agent"
	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
)

type agentLogsInput struct {
	Workspace string `json:"workspace"           jsonschema:"required"`
	Name      string `json:"name"                jsonschema:"required"`
	MaxBytes  int    `json:"max_bytes,omitempty"`
}

type agentLogsOutput struct {
	Workspace string           `json:"workspace"`
	Name      string           `json:"name"`
	Turn      int              `json:"turn"`
	Status    agenttask.Status `json:"status"`
	Logs      string           `json:"logs"`
	Truncated bool             `json:"truncated"`
}

func (cmd *ServeCmd) agentLogs(ctx context.Context, in agentLogsInput) (agentLogsOutput, error) {
	if err := requireWorkspace(in.Workspace, in.Name); err != nil {
		return agentLogsOutput{}, err
	}
	if err := requireField("name", in.Name); err != nil {
		return agentLogsOutput{}, err
	}
	if in.MaxBytes < 0 {
		return agentLogsOutput{}, errors.New("max_bytes cannot be negative")
	}
	limit := min(in.MaxBytes, taskLogMaxCap)
	if limit == 0 {
		limit = taskLogDefaultCap
	}
	tasks, err := agentcmd.Open(cmd.GlobalFlags)
	if err != nil {
		return agentLogsOutput{}, err
	}
	ref := agentcmd.TaskRef{Workspace: in.Workspace, Name: in.Name}
	poll, err := tasks.RecentOutput(ctx, ref, limit)
	if err != nil {
		return agentLogsOutput{}, err
	}
	return recentAgentOutput(in.Workspace, poll, limit), nil
}

func recentAgentOutput(workspace string, poll *agenttask.PollResult, limit int) agentLogsOutput {
	data := poll.Data[max(0, len(poll.Data)-limit):]
	truncated := poll.Offset > int64(len(data)) || poll.State.OutputBytes > poll.Offset ||
		!utf8.Valid(data)
	return agentLogsOutput{
		Workspace: workspace,
		Name:      poll.State.Name,
		Turn:      poll.State.Turn,
		Status:    poll.State.Status,
		Logs:      batch.Printable(strings.ToValidUTF8(string(data), "")),
		Truncated: truncated,
	}
}
