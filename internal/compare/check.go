package compare

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/restricted"
	"github.com/devsy-org/devsy/pkg/random"
)

type CheckRequest struct {
	Provider string
	Command  string
	Log      io.Writer
}

type CheckResult struct {
	Comparison string `json:"comparison"`
	Candidate  string `json:"candidate"`
	Tree       string `json:"tree"`
	Provider   string `json:"provider"`
	Passed     bool   `json:"passed"`
}

func (req CheckRequest) validate(c *Comparison, cand *Candidate) error {
	if err := c.keepable(cand); err != nil {
		return err
	}
	if strings.TrimSpace(req.Command) == "" || req.Provider == "" {
		return errors.New("a provider and a test command are required")
	}
	if !batch.IsObject(cand.Tree) || !batch.IsObject(c.Base) {
		return errors.New("missing or invalid comparison tree or base")
	}
	return nil
}

func (r *Runner) Check(
	ctx context.Context, c *Comparison, cand *Candidate, req CheckRequest,
) (*CheckResult, error) {
	if err := req.validate(c, cand); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "devsy-check-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	p := paths{checkout: filepath.Join(dir, "source")}
	if err := r.checkout(ctx, c, p); err != nil {
		return nil, err
	}
	if err := git(ctx, p.checkout, "read-tree", "--reset", "-u", cand.Tree); err != nil {
		return nil, fmt.Errorf("restore the saved candidate: %w", err)
	}
	if err := restricted.CheckSource(p.checkout, "", ""); err != nil {
		return nil, err
	}
	return r.checkCopy(ctx, p.checkout, req, CheckResult{
		Comparison: c.Name, Candidate: cand.ID, Provider: req.Provider, Tree: cand.Tree,
	})
}

type cleanupError struct {
	error
	beforeCleanup error
}

func (e *cleanupError) Unwrap() error { return e.error }

func (r *Runner) checkCopy(
	ctx context.Context, dir string, req CheckRequest, result CheckResult,
) (checked *CheckResult, err error) {
	ws := r.Workspaces(req.Provider)
	id := "check-" + random.String(20)
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		if removeErr := ws.Delete(cleanup, id, req.Log); removeErr != nil {
			err = &cleanupError{
				error: errors.Join(
					err,
					fmt.Errorf("delete check workspace %s: %w", id, removeErr),
				),
				beforeCleanup: err,
			}
		}
	}()
	if err := ws.Up(ctx, batch.UpRequest{
		ID: id, Dir: dir, Log: req.Log, Extra: []string{names.Flag(names.NoHostCredentials)},
	}); err != nil {
		return nil, fmt.Errorf("start check workspace: %w", err)
	}
	if err := verifyCheckout(ctx, ws, id, result.Tree); err != nil {
		return nil, err
	}
	script, err := batch.RenderScript(req.Command, nil, false)
	if err != nil {
		return nil, err
	}
	err = ws.Exec(ctx, id, batch.Streams{Script: script, Stdout: req.Log, Stderr: req.Log})
	result.Passed = err == nil
	return &result, err
}

func verifyCheckout(ctx context.Context, ws batch.Workspaces, id, tree string) error {
	out := batch.NewLimitedBuffer(maxTreeBytes)
	if err := ws.Exec(
		ctx,
		id,
		batch.Streams{Script: batch.SnapshotScript, Stdout: out, Stderr: io.Discard},
	); err != nil {
		return fmt.Errorf("read check workspace files: %w", err)
	}
	if strings.TrimSpace(out.String()) != tree {
		return errors.New(
			"workspace files differ from the saved candidate after setup; check not run",
		)
	}
	return nil
}
