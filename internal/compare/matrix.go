package compare

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"golang.org/x/sync/errgroup"
)

type MatrixRequest struct {
	Providers []string
	Command   string
	Parallel  int
	Timeout   time.Duration
}

type TargetResult struct {
	Provider string `json:"provider"`
	Ran      bool   `json:"ran"`
	Passed   bool   `json:"passed"`
}

type MatrixResult struct {
	Comparison string         `json:"comparison"`
	Candidate  string         `json:"candidate"`
	Tree       string         `json:"tree"`
	Passed     bool           `json:"passed"`
	Targets    []TargetResult `json:"targets"`
}

func (req MatrixRequest) validate(c *Comparison, candidate *Candidate) error {
	if len(req.Providers) == 0 || len(req.Providers) > MaxCandidates {
		return fmt.Errorf("specify between 1 and %d target providers", MaxCandidates)
	}
	if req.Timeout <= 0 || req.Parallel <= 0 || req.Parallel > MaxParallel {
		return fmt.Errorf("supply a positive timeout and parallelism from 1 to %d", MaxParallel)
	}
	seen := make(map[string]bool, len(req.Providers))
	for _, name := range req.Providers {
		if seen[name] {
			return fmt.Errorf("duplicate target provider %q", name)
		}
		seen[name] = true
	}
	return (CheckRequest{Provider: req.Providers[0], Command: req.Command}).validate(c, candidate)
}

func (r *Runner) Matrix(
	ctx context.Context,
	c *Comparison,
	candidate *Candidate,
	req MatrixRequest,
) (*MatrixResult, error) {
	if err := req.validate(c, candidate); err != nil {
		return nil, err
	}
	result := &MatrixResult{
		Comparison: c.Name, Candidate: candidate.ID, Tree: candidate.Tree,
		Targets: make([]TargetResult, len(req.Providers)),
	}
	failures := make([]error, len(req.Providers))
	var group errgroup.Group
	group.SetLimit(req.Parallel)
	for i, provider := range req.Providers {
		target := &result.Targets[i]
		target.Provider = provider
		group.Go(func() error {
			if ctx.Err() != nil {
				return nil
			}
			timed, cancel := context.WithTimeout(ctx, req.Timeout)
			defer cancel()
			checked, err := r.Check(
				timed,
				c,
				candidate,
				CheckRequest{Provider: provider, Command: req.Command, Log: io.Discard},
			)
			target.Ran = checked != nil
			target.Passed = target.Ran && checked.Passed && err == nil
			if err != nil {
				failures[i] = fmt.Errorf("check on %s: %w", provider, err)
			}
			return nil
		})
	}
	_ = group.Wait()
	err := errors.Join(errors.Join(failures...), ctx.Err())
	result.Passed = err == nil
	return result, err
}
