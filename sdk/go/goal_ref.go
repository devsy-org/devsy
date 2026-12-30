package devsy

import (
	"context"
	"errors"
)

const exitGoalNotDelivered = 3

type GoalRefOptions struct {
	RequireCommit    string
	RequireDelivered bool
}

type GoalRefVerification struct {
	GoalVerification
	RequirementsMet bool `json:"requirementsMet"`
}

func (c *Client) VerifyGoalRef(
	ctx context.Context, repository, goalID string, opts GoalRefOptions,
) (*GoalRefVerification, error) {
	if repository == "" || goalID == "" {
		return nil, errors.New("a local repository and a goal ID are required")
	}
	args := []string{cmdAgent, "verify", "--from-git=" + goalID}
	if opts.RequireCommit != "" {
		args = append(args, "--require-commit="+opts.RequireCommit)
	}
	if opts.RequireDelivered {
		args = append(args, "--require-delivered")
	}
	out, err := c.run(ctx, invocation{args: append(args, "--", repository)})
	return goalRefResult(out, err, goalID, opts)
}

func goalRefResult(
	out []byte, err error, goalID string, opts GoalRefOptions,
) (*GoalRefVerification, error) {
	code := 0
	if reported, ok := errors.AsType[*Error](err); ok {
		code = reported.ExitCode
	} else if err != nil {
		return nil, err
	}
	switch code {
	case 0, exitEvidenceMismatch, exitGoalNotDelivered:
		verdict, ok := readVerification(out)
		if ok && verdict.ID == goalID && validGoalRefVerdict(verdict, code, opts) {
			return &GoalRefVerification{
				GoalVerification: *verdict,
				RequirementsMet:  err == nil,
			}, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return nil, errors.New("devsy: local Git evidence verification returned an invalid verdict")
}

func validGoalRefVerdict(verdict *GoalVerification, code int, opts GoalRefOptions) bool {
	if verdict.Outcome == "" || verdict.Matches != (len(verdict.Problems) == 0) {
		return false
	}
	if !verdict.Matches {
		return code == exitEvidenceMismatch
	}
	return validGoalRefDelivery(verdict.Outcome, code, opts)
}

func validGoalRefDelivery(outcome string, code int, opts GoalRefOptions) bool {
	if outcome != "delivered" && (opts.RequireDelivered || opts.RequireCommit != "") {
		return code == exitGoalNotDelivered
	}
	return code == 0 || (code == exitGoalNotDelivered && opts.RequireCommit != "")
}
