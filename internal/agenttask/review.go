package agenttask

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

const (
	ReviewLimit    = 200 << 10
	GuardedDiscard = "discard-guarded"
)

var errStaleReview = errors.New(
	"the task or its files changed after review; review the change again",
)

type Review struct {
	State *State `json:"state"`
	ID    string `json:"id,omitempty"`
	Diff  string `json:"diff"`
}

type DiffBuffer struct {
	text  strings.Builder
	Limit int
}

func (b *DiffBuffer) Write(p []byte) (int, error) {
	b.text.Write(p[:min(len(p), b.Limit-b.text.Len())])
	return len(p), nil
}

func (b *DiffBuffer) String() string { return b.text.String() }

type KeepOptions struct {
	Branch   string
	ReviewID string
}

type taskSnapshot struct {
	state *State
	tree  string
}

func (p taskSnapshot) id() string {
	return fmt.Sprintf(
		"%s:%d:%d:%s",
		p.state.Name,
		p.state.Created.UnixNano(),
		p.state.Turn,
		p.tree,
	)
}

func (p taskSnapshot) checkReview(id string) error {
	if id != "" && (p.state.Discarded || id != p.id()) {
		return errStaleReview
	}
	return nil
}

func (s Store) snapshotForKeep(ctx context.Context, name string) (taskSnapshot, error) {
	state, err := s.Resolve(name)
	if err != nil {
		return taskSnapshot{}, err
	}
	if err := keepable(state); err != nil {
		return taskSnapshot{}, err
	}
	tree, err := (repo{dir: state.Dir}).snapshot(ctx, s.taskDir(state.Name))
	return taskSnapshot{state: state, tree: tree}, err
}

func (s Store) Review(ctx context.Context, name string) (*Review, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	result, err := s.snapshotForKeep(ctx, name)
	unlock()
	if err != nil {
		return nil, err
	}
	out := &DiffBuffer{Limit: ReviewLimit + 1}
	r := repo{dir: result.state.Dir}
	if err := r.run(
		ctx,
		nil,
		out,
		"diff",
		"--binary",
		"--no-ext-diff",
		"--no-textconv",
		"--no-color",
		result.state.BaseTree,
		result.tree,
	); err != nil {
		return nil, err
	}
	review := &Review{State: result.state, Diff: out.String()}
	if len(review.Diff) <= ReviewLimit {
		review.ID = result.id()
	}
	return review, nil
}
