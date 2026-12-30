package compare

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/internal/batch"
)

type Patch struct {
	Comparison string `json:"comparison"`
	Candidate  string `json:"candidate"`
	Base       string `json:"base"`
	Tree       string `json:"tree"`
	Path       string `json:"path"`
}

func (s Store) Export(
	ctx context.Context,
	c *Comparison,
	cand *Candidate,
	path string,
) (*Patch, error) {
	if err := c.keepable(cand); err != nil {
		return nil, err
	}
	if !batch.IsObject(c.Base) || !batch.IsObject(cand.Tree) {
		return nil, errors.New("invalid comparison base or candidate tree")
	}
	if path == "" {
		return nil, errors.New("choose an output file for the patch")
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".devsy-patch-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	call := batch.GitCall{Dir: s.source(c.Name), Stdout: file}
	err = batch.Git(ctx, call, "diff", "--binary", "--full-index", "--no-renames",
		"--no-ext-diff", "--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/",
		"--unified=3", "--submodule=short", "--ignore-submodules=none",
		c.Base, cand.Tree, "--")
	if err := errors.Join(err, file.Close(), ctx.Err()); err != nil {
		return nil, fmt.Errorf("write candidate patch: %w", err)
	}
	if err := os.Link(file.Name(), path); err != nil {
		return nil, fmt.Errorf("create patch without replacing an existing file: %w", err)
	}
	return &Patch{
		Comparison: c.Name,
		Candidate:  cand.ID,
		Base:       c.Base,
		Tree:       cand.Tree,
		Path:       path,
	}, nil
}
