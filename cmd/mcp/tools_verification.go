package mcp

import (
	"context"
	"errors"
	"strings"

	"github.com/devsy-org/devsy/internal/goal"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type verificationInput struct {
	Repository       string  `json:"repository"                  jsonschema:"required"`
	GoalID           string  `json:"goal_id"                     jsonschema:"required"`
	RequireDelivered bool    `json:"require_delivered,omitempty"`
	RequireCommit    *string `json:"require_commit,omitempty"`
}

type verificationOutput struct {
	GoalID       string `json:"goal_id"`
	Outcome      string `json:"outcome"`
	Matches      bool   `json:"matches"`
	Accepted     bool   `json:"accepted"`
	ProblemCount int    `json:"problem_count"`
}

func registerGoalVerification(s *sdkmcp.Server) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "goal_verify",
		Annotations: readOnlyTool(),
		Description: "Verify saved goal evidence in a local Git repository without checkout or fetch. " +
			"matches reports evidence integrity only. Set require_delivered or a full require_commit ID " +
			"and check accepted to require delivery. Does not authenticate the author or rerun tests.",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in verificationInput,
	) (*sdkmcp.CallToolResult, verificationOutput, error) {
		out, err := verifyGoal(ctx, in)
		if err != nil {
			return errorResult(err), verificationOutput{}, nil
		}
		return nil, out, nil
	}))
}

func verifyGoal(ctx context.Context, in verificationInput) (verificationOutput, error) {
	if strings.TrimSpace(in.Repository) == "" {
		return verificationOutput{}, errors.New("provide a local repository")
	}
	var commit string
	if in.RequireCommit != nil {
		commit = *in.RequireCommit
		if !goal.FullCommitID(commit) {
			return verificationOutput{}, errors.New("require_commit needs a full Git commit ID")
		}
	}
	v, err := goal.VerifyRef(ctx, in.Repository, in.GoalID)
	if err != nil {
		return verificationOutput{}, errors.New(
			"could not verify the requested local goal evidence",
		)
	}
	return verificationOutput{
		GoalID: v.ID, Outcome: v.Outcome, Matches: v.Matches, ProblemCount: len(v.Problems),
		Accepted: v.Accepts(in.RequireDelivered, commit),
	}, nil
}
