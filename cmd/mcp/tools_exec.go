package mcp

import (
	"context"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"github.com/devsy-org/devsy/pkg/workspace"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// durationToSeconds rounds up so any non-zero sub-second value becomes at
// least 1s instead of truncating to 0 and falling through to defaults.
func durationToSeconds(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int(math.Ceil(d.Seconds()))
}

// execInput is the workspace_exec payload.
type execInput struct {
	Name           string            `json:"name"                      jsonschema:"required"`
	Command        []string          `json:"command"                   jsonschema:"required"`
	Workdir        string            `json:"workdir,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	IDLabels       []string          `json:"id_labels,omitempty"       jsonschema:"Extra container labels (key=value) that only narrow the match within the named workspace. Local Docker workspaces started with a custom --id-label use their saved identity."` //nolint:lll // schema description must stay one struct tag
	TimeoutSeconds int               `json:"timeout_seconds,omitempty"`
	Stdin          string            `json:"stdin,omitempty"`
}

func stdinReader(text string) io.Reader {
	if text == "" {
		return nil
	}
	return strings.NewReader(text)
}

type execOutput struct {
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	ExitCode   int    `json:"exit_code"`
	DurationMS int64  `json:"duration_ms"`
	Truncated  bool   `json:"truncated"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	Clamped    bool   `json:"clamped,omitempty"`
	// Error rides inside execOutput because the SDK overwrites
	// CallToolResult.StructuredContent with the marshalled typed output, which
	// would otherwise drop the classified payload on partial-output failures.
	Error *ErrorPayload `json:"error,omitempty"`
}

func registerExecTool(s *sdkmcp.Server, cmd *ServeCmd, sem *opSemaphore) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "workspace_exec",
		Annotations: changingTool(true),
		Description: "Run a one-shot command in a running workspace container. The " +
			"workspace name must match workspace_list; the workspace must already be " +
			"started (use workspace_start if not). 'command' is argv, NOT a shell " +
			"string - pass [\"sh\", \"-c\", \"...\"] to use a shell. 'stdin' is " +
			"written to the command's input, so [\"tee\", \"path\"] with 'stdin' " +
			"writes a file without shell quoting. Each output " +
			"stream is capped; long output is truncated tail-only with a marker.",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in execInput,
	) (*sdkmcp.CallToolResult, execOutput, error) {
		if in.Name == "" {
			return errorResult(fmt.Errorf("name is required")), execOutput{}, nil
		}
		if len(in.Command) == 0 {
			return errorResult(fmt.Errorf("command is required")), execOutput{}, nil
		}

		release, err := sem.acquire(ctx)
		if err != nil {
			return errorResult(err), execOutput{}, nil
		}
		defer release()

		stdout := NewBoundedBuffer(cmd.ExecOutputCap)
		stderr := NewBoundedBuffer(cmd.ExecOutputCap)

		res, err := workspace.ExecOneShot(ctx, workspace.ExecOneShotOptions{
			WorkspaceName:         in.Name,
			Command:               in.Command,
			Workdir:               in.Workdir,
			Env:                   in.Env,
			IDLabels:              in.IDLabels,
			TimeoutSeconds:        in.TimeoutSeconds,
			TimeoutSecondsDefault: durationToSeconds(cmd.ExecTimeoutDefault),
			TimeoutSecondsMax:     durationToSeconds(cmd.ExecTimeoutMax),
			Owner:                 cmd.Owner,
			Context:               cmd.Context,
			Provider:              cmd.Provider,
			Stdin:                 stdinReader(in.Stdin),
			Stdout:                stdout,
			Stderr:                stderr,
		})
		// Populate output from whatever was captured. A cancelled or timed-out
		// exec may still have written partial stdout/stderr that's useful to
		// the caller, so read the buffers unconditionally.
		out := execOutput{
			Stdout:    stdout.String(),
			Stderr:    stderr.String(),
			Truncated: stdout.Truncated() || stderr.Truncated(),
		}
		if res != nil {
			out.ExitCode = res.ExitCode
			out.DurationMS = res.DurationMS
			out.TimedOut = res.TimedOut
			out.Clamped = res.Clamped
		}
		if err != nil {
			payload := ClassifyError(err)
			out.Error = &payload
			return errorResult(err), out, nil
		}
		return nil, out, nil
	}))
}
