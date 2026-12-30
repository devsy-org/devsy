package mcp

import (
	"context"
	"fmt"
	"time"

	comparecmd "github.com/devsy-org/devsy/cmd/compare"
	"github.com/devsy-org/devsy/internal/compare"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type compareMatrixInput struct {
	Name            string   `json:"name"                      jsonschema:"required"`
	Candidate       string   `json:"candidate"                 jsonschema:"required"`
	RequireTree     string   `json:"require_tree"              jsonschema:"required"`
	TargetProviders []string `json:"target_providers"          jsonschema:"required"`
	TestCommand     string   `json:"test_command"              jsonschema:"required"`
	TimeoutSeconds  *int     `json:"timeout_seconds,omitempty" jsonschema:"Seconds per target (1–3600, default 3600)"`
	Parallel        *int     `json:"parallel,omitempty"        jsonschema:"Targets run at once (1–16, default 2)"`
}

func (in compareMatrixInput) request() (compare.MatrixRequest, error) {
	const maxSeconds = int(compare.DefaultTimeout / time.Second)
	req := compare.MatrixRequest{
		Providers: in.TargetProviders, Command: in.TestCommand,
		Timeout: compare.DefaultTimeout, Parallel: 2,
	}
	if in.TimeoutSeconds != nil {
		seconds := *in.TimeoutSeconds
		if seconds < 1 || seconds > maxSeconds {
			return compare.MatrixRequest{}, fmt.Errorf(
				"timeout_seconds must be between 1 and %d",
				maxSeconds,
			)
		}
		req.Timeout = time.Duration(seconds) * time.Second
	}
	if in.Parallel != nil {
		n := *in.Parallel
		if n < 1 || n > compare.MaxParallel {
			return compare.MatrixRequest{}, fmt.Errorf(
				"parallel must be between 1 and %d",
				compare.MaxParallel,
			)
		}
		req.Parallel = n
	}
	return req, nil
}

func checkMatrixProviders(fixed string, targets []string) error {
	if fixed == "" {
		return nil
	}
	for _, target := range targets {
		if target != fixed {
			return fmt.Errorf("server is fixed to provider %q, not %q", fixed, target)
		}
	}
	return nil
}

func (cmd *ServeCmd) compareMatrix(
	ctx context.Context, in compareMatrixInput, sem *opSemaphore,
) (*compare.MatrixResult, error) {
	req, err := in.request()
	if err != nil {
		return nil, err
	}
	if err := checkMatrixProviders(cmd.Provider, req.Providers); err != nil {
		return nil, err
	}
	release, err := sem.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return comparecmd.RunMatrix(ctx, cmd.GlobalFlags, comparecmd.MatrixSelection{
		Name: in.Name, Candidate: in.Candidate, Tree: in.RequireTree,
	}, req)
}

func registerCompareMatrix(s *sdkmcp.Server, cmd *ServeCmd, sem *opSemaphore) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "compare_matrix",
		Annotations: changingTool(true),
		Description: "Experimental. Start fresh workspaces on the explicitly named providers, run the " +
			"shell test command on the exact reviewed tree and remove the check workspaces. " +
			"Pass the full require_tree from a complete single-candidate compare_diff. " +
			"Use 1–16 distinct initialized providers. Only run commands and use providers the person " +
			"has agreed to. Results are in target order, including on failure. Never keeps the candidate.",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in compareMatrixInput,
	) (*sdkmcp.CallToolResult, any, error) {
		report, err := cmd.compareMatrix(ctx, in, sem)
		if report == nil {
			return errorResult(err), nil, nil
		}
		res := jsonText(report)
		res.IsError = res.IsError || !report.Passed || err != nil
		if err != nil {
			res.Content = append(res.Content, errorResult(err).Content...)
		}
		return res, report, nil
	}))
}
