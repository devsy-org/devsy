package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/task"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	taskSubmitTimeout   = 2 * time.Minute
	taskLogDefaultCap   = 16 * 1024
	taskLogMaxCap       = 256 * 1024
	taskLogLineLookback = 8 * 1024
	statusEventPrefix   = `{"kind":"status",`
)

type taskIDInput struct {
	TaskID string `json:"operation_id" jsonschema:"required"`
}

type taskLogsInput struct {
	TaskID   string `json:"operation_id"        jsonschema:"required"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

type taskSubmitted struct {
	TaskID    string `json:"operation_id"`
	RunID     string `json:"run_id,omitempty"`
	Workspace string `json:"workspace,omitempty"`
}

type taskStatusOutput struct {
	TaskID          string `json:"operation_id"`
	RunID           string `json:"run_id,omitempty"`
	Workspace       string `json:"workspace,omitempty"`
	Status          string `json:"status"`
	Done            bool   `json:"done"`
	Phase           string `json:"phase,omitempty"`
	Step            string `json:"step,omitempty"`
	Error           string `json:"error,omitempty"`
	ErrorCode       string `json:"error_code,omitempty"`
	ErrorHint       string `json:"error_hint,omitempty"`
	ElapsedSeconds  int    `json:"elapsed_seconds"`
	ContainerID     string `json:"container_id,omitempty"`
	WorkspaceFolder string `json:"workspace_folder,omitempty"`
}

type taskLogsOutput struct {
	Logs      string `json:"logs"`
	Truncated bool   `json:"truncated"`
}

func registerTaskTools(s *sdkmcp.Server) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "operation_status",
		Annotations: readOnlyTool(),
		Description: "Get the progress of a background task started by workspace_create " +
			"or workspace_start with background=true. Poll until 'done' is true, then " +
			"check 'status' (succeeded or failed).",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in taskIDInput,
	) (*sdkmcp.CallToolResult, any, error) {
		out, err := handleTaskStatus(ctx, in.TaskID)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return nil, out, nil
	}))

	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "operation_logs",
		Annotations: readOnlyTool(),
		Description: "Read the newest output of a background task while it runs. " +
			"'max_bytes' defaults to 16384. For the result of each build and " +
			"lifecycle step, use workspace_setup_logs.",
	}, safeHandler(func(
		_ context.Context, _ *sdkmcp.CallToolRequest, in taskLogsInput,
	) (*sdkmcp.CallToolResult, any, error) {
		out, err := handleTaskLogs(in)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return nil, out, nil
	}))

	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "operation_cancel",
		Annotations: changingTool(true),
		Description: "Cancel a running background task.",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in taskIDInput,
	) (*sdkmcp.CallToolResult, opOK, error) {
		return opResultHandler(func() error { return cancelTask(ctx, in.TaskID) })
	}))
}

func openTaskState(taskID string) (*task.Store, *task.State, error) {
	if err := requireField("operation_id", taskID); err != nil {
		return nil, nil, err
	}
	store, err := task.NewStore()
	if err != nil {
		return nil, nil, err
	}
	state, err := store.Get(taskID)
	if err != nil {
		return nil, nil, err
	}
	return store, state, nil
}

func handleTaskStatus(ctx context.Context, taskID string) (taskStatusOutput, error) {
	store, state, err := openTaskState(taskID)
	if err != nil {
		return taskStatusOutput{}, err
	}
	if reconciled, err := store.ReconcileTask(ctx, taskID); err == nil {
		state = reconciled
	}
	return newTaskStatusOutput(state, time.Now()), nil
}

func newTaskStatusOutput(state *task.State, now time.Time) taskStatusOutput {
	end := now
	if state.Status.Terminal() {
		end = state.UpdatedAt
	}
	out := taskStatusOutput{
		TaskID:         state.ID,
		RunID:          state.RunID,
		Workspace:      state.WorkspaceID,
		Status:         string(state.Status),
		Done:           state.Status.Terminal(),
		Phase:          state.Phase,
		Step:           state.Step,
		Error:          state.Error,
		ErrorCode:      state.ErrorCode,
		ErrorHint:      state.ErrorHint,
		ElapsedSeconds: int(end.Sub(state.StartedAt).Seconds()),
	}
	if state.Result != nil {
		if state.Result.ContainerDetails != nil {
			out.ContainerID = state.Result.ContainerDetails.ID
		}
		if state.Result.SubstitutionContext != nil {
			out.WorkspaceFolder = state.Result.SubstitutionContext.ContainerWorkspaceFolder
		}
	}
	return out
}

func handleTaskLogs(in taskLogsInput) (taskLogsOutput, error) {
	if _, _, err := openTaskState(in.TaskID); err != nil {
		return taskLogsOutput{}, err
	}
	path, err := config.DefaultPathManager().ProcessStreamsFile(task.WorkerProcessName(in.TaskID))
	if err != nil {
		return taskLogsOutput{}, err
	}
	limit := in.MaxBytes
	if limit <= 0 {
		limit = taskLogDefaultCap
	}
	limit = min(limit, taskLogMaxCap)
	logs, truncated, err := tailFile(path, int64(limit)+taskLogLineLookback)
	if err != nil {
		return taskLogsOutput{}, err
	}
	logs = withoutStatusEvents(logs)
	if excess := len(logs) - limit; excess > 0 {
		logs, truncated = strings.ToValidUTF8(logs[excess:], ""), true
	}
	return taskLogsOutput{Logs: logs, Truncated: truncated}, nil
}

func tailFile(path string, limit int64) (string, bool, error) {
	f, err := os.Open(path) // #nosec G304 -- path derived from a validated task ID
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	offset := max(info.Size()-limit, 0)
	data, err := io.ReadAll(io.NewSectionReader(f, offset, limit))
	if err != nil {
		return "", false, err
	}
	data, err = withoutCutStatusEvent(f, offset, data)
	if err != nil {
		return "", false, err
	}
	return strings.ToValidUTF8(string(data), ""), offset > 0, nil
}

func withoutCutStatusEvent(f io.ReaderAt, offset int64, data []byte) ([]byte, error) {
	before := min(offset, taskLogLineLookback)
	head, err := io.ReadAll(io.NewSectionReader(f, offset-before, before))
	if err != nil {
		return nil, err
	}
	newline := bytes.LastIndexByte(head, '\n')
	if newline < 0 && before < offset {
		return data, nil
	}
	cut, rest, _ := bytes.Cut(data, []byte("\n"))
	line := slices.Concat(head[newline+1:], cut)
	if !bytes.HasPrefix(line, []byte(statusEventPrefix)) {
		return data, nil
	}
	return rest, nil
}

func withoutStatusEvents(logs string) string {
	var kept strings.Builder
	for line := range strings.Lines(logs) {
		if !strings.HasPrefix(line, statusEventPrefix) {
			kept.WriteString(line)
		}
	}
	return kept.String()
}

func cancelTask(ctx context.Context, taskID string) error {
	store, state, err := openTaskState(taskID)
	if err != nil {
		return err
	}
	if state.Status.Terminal() {
		return fmt.Errorf("task %s already %s", taskID, state.Status)
	}
	return store.Open(taskID).CancelContext(ctx)
}

func detachedUpArgs(g *flags.GlobalFlags, in createInput) ([]string, error) {
	for field, value := range map[string]string{"source": in.Source, "name": in.Name} {
		if strings.HasPrefix(value, "-") {
			return nil, fmt.Errorf("%s must not start with '-'", field)
		}
	}
	if _, err := parseExpiresAfter(in.ExpiresAfter); err != nil {
		return nil, err
	}
	provider := in.Provider
	if provider == "" {
		provider = g.Provider
	}
	ide := in.IDE
	if ide == "" {
		ide = "none"
	}
	args := []string{"workspace", "up", in.Source}
	if provider2.ParseWorkspaceSource(in.Source) != nil {
		args[2] = names.Flag(names.Source) + "=" + in.Source
	}
	for _, flag := range []struct{ name, value string }{
		{names.ID, in.Name},
		{names.Provider, provider},
		{names.Context, g.Context},
		{names.IDE, ide},
		{names.DevContainerPath, in.DevcontainerPath},
		{names.MachineProfile, in.MachineProfile},
		{names.ExpiresAfter, in.ExpiresAfter},
		{names.OnExpiry, in.OnExpiry},
		{names.ResultFormat, "json"},
	} {
		if flag.value != "" {
			args = append(args, names.Flag(flag.name)+"="+flag.value)
		}
	}
	return append(args, names.Flag(names.RequireTrust), names.Flag(names.Detach)), nil
}

func submitDetachedUp(
	ctx context.Context, g *flags.GlobalFlags, in createInput,
) (taskSubmitted, error) {
	args, err := detachedUpArgs(g, in)
	if err != nil {
		return taskSubmitted{}, err
	}
	executable, err := os.Executable()
	if err != nil {
		return taskSubmitted{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, taskSubmitTimeout)
	defer cancel()

	stdout := NewBoundedBuffer(taskLogDefaultCap)
	stderr := NewBoundedBuffer(taskLogDefaultCap)
	cmd := exec.CommandContext(ctx, executable, args...) // #nosec G204 -- own binary, flag values
	cmd.Stdout, cmd.Stderr = stdout, stderr
	runErr := cmd.Run()

	submitted, err := parseTaskSubmission(stdout.String())
	if err != nil {
		if runErr != nil {
			return taskSubmitted{}, fmt.Errorf("start background task: %w: %s",
				runErr, strings.TrimSpace(stdout.String()+stderr.String()))
		}
		return taskSubmitted{}, err
	}
	if _, state, err := openTaskState(submitted.TaskID); err == nil {
		submitted.Workspace = state.WorkspaceID
	}
	return submitted, nil
}

func parseTaskSubmission(output string) (taskSubmitted, error) {
	for line := range strings.Lines(output) {
		var envelope devcconfig.TaskEnvelope
		if json.Unmarshal([]byte(line), &envelope) != nil {
			continue
		}
		if envelope.Kind == devcconfig.KindTask && envelope.ID != "" {
			return taskSubmitted{TaskID: envelope.ID, RunID: envelope.RunID}, nil
		}
	}
	return taskSubmitted{}, errors.New("no background task was reported")
}
