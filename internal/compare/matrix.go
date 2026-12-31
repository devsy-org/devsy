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

type MatrixPhase string

type MatrixOutcome string

type MatrixReason string

const (
	MatrixPhasePreparation  MatrixPhase   = "preparation"
	MatrixPhaseCommand      MatrixPhase   = "command"
	MatrixOutcomeNotRun     MatrixOutcome = "not_run"
	MatrixOutcomePassed     MatrixOutcome = "passed"
	MatrixOutcomeFailed     MatrixOutcome = "failed"
	MatrixReasonPreparation MatrixReason  = "preparation_failed"
	MatrixReasonCommand     MatrixReason  = "command_failed"
	MatrixReasonCanceled    MatrixReason  = "canceled"
	MatrixReasonTimeout     MatrixReason  = "timed_out"
)

type TargetResult struct {
	Provider      string        `json:"provider"`
	Ran           bool          `json:"ran"`
	Passed        bool          `json:"passed"`
	Phase         MatrixPhase   `json:"phase"`
	Outcome       MatrixOutcome `json:"outcome"`
	Reason        MatrixReason  `json:"reason,omitempty"`
	CleanupFailed bool          `json:"cleanup_failed"`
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
			if err := ctx.Err(); err != nil {
				target.record(nil, err)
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
			target.record(checked, err)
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

func (t *TargetResult) record(checked *CheckResult, err error) {
	t.Phase = MatrixPhasePreparation
	t.Outcome = MatrixOutcomeNotRun
	if checked != nil {
		t.Ran = true
		t.Phase = MatrixPhaseCommand
		t.Outcome = MatrixOutcomeFailed
		if checked.Passed {
			t.Outcome = MatrixOutcomePassed
			t.Passed = err == nil
		}
	}
	if cleanup, ok := errors.AsType[*cleanupError](err); ok {
		t.CleanupFailed = true
		err = cleanup.beforeCleanup
	}
	if err != nil {
		t.Reason = matrixReason(err, t.Phase)
	}
}

func matrixReason(err error, phase MatrixPhase) MatrixReason {
	if errors.Is(err, context.Canceled) {
		return MatrixReasonCanceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return MatrixReasonTimeout
	}
	if phase == MatrixPhaseCommand {
		return MatrixReasonCommand
	}
	return MatrixReasonPreparation
}
