package devsy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

const exitEvidenceMismatch = 2

type GoalVerification struct {
	ID       string   `json:"id"`
	Outcome  string   `json:"outcome"`
	Matches  bool     `json:"matches"`
	Problems []string `json:"problems"`
}

func (c *Client) VerifyGoal(ctx context.Context, evidenceDir string) (*GoalVerification, error) {
	if evidenceDir == "" {
		return nil, errors.New("an evidence folder is required")
	}
	out, err := c.run(ctx, invocation{args: []string{cmdAgent, "verify", "--", evidenceDir}})
	var reported *Error
	mismatch := errors.As(err, &reported) && reported.ExitCode == exitEvidenceMismatch
	if err != nil && !mismatch {
		return nil, err
	}
	verdict, ok := readVerification(out)
	if ok && verdict.Matches != mismatch {
		return verdict, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, fmt.Errorf(
		"devsy: read the verification (needs devsy 1.39.0 or later): unexpected output %q", out,
	)
}

func readVerification(out []byte) (*GoalVerification, bool) {
	var reply struct {
		ID       string    `json:"id"`
		Outcome  *string   `json:"outcome"`
		Matches  *bool     `json:"matches"`
		Problems []*string `json:"problems"`
	}
	if err := json.Unmarshal(out, &reply); err != nil {
		return nil, false
	}
	if reply.ID == "" || reply.Outcome == nil || reply.Matches == nil || reply.Problems == nil {
		return nil, false
	}
	verdict := &GoalVerification{
		ID: reply.ID, Outcome: *reply.Outcome, Matches: *reply.Matches, Problems: []string{},
	}
	for _, problem := range reply.Problems {
		if problem == nil {
			return nil, false
		}
		verdict.Problems = append(verdict.Problems, *problem)
	}
	return verdict, true
}
