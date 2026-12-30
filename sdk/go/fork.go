package devsy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

type ForkOptions struct {
	Source   string
	ID       string
	Provider string
	Folder   string
	Commit   string
}

type ForkResult struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Folder   string `json:"folder"`
	Commit   string `json:"commit"`
}

var (
	forkWorkspaceID = regexp.MustCompile(`^[a-z0-9-]{1,48}$`)
	forkProvider    = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	forkCommitID    = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
)

func (c *Client) Fork(ctx context.Context, opts ForkOptions) (*ForkResult, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	folder, err := filepath.Abs(opts.Folder)
	if err != nil {
		return nil, fmt.Errorf("resolve the checkout folder: %w", err)
	}
	out, err := c.run(ctx, invocation{args: []string{
		cmdWorkspace, "fork", "--id=" + opts.ID, "--to=" + opts.Provider,
		"--workspace-folder=" + folder, "--require-commit=" + opts.Commit, "--", opts.Source,
	}})
	if err != nil {
		return nil, err
	}
	expected := ForkResult{
		ID:       opts.ID,
		Provider: opts.Provider,
		Folder:   folder,
		Commit:   opts.Commit,
	}
	return parseForkResult(out, expected)
}

func parseForkResult(out []byte, expected ForkResult) (*ForkResult, error) {
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		return nil, fmt.Errorf("devsy: read workspace fork result: %w", err)
	}
	if got["id"] != expected.ID || got["provider"] != expected.Provider ||
		got["folder"] != expected.Folder || got["commit"] != expected.Commit {
		return nil, errors.New("devsy: workspace fork returned an unexpected result")
	}
	return &expected, nil
}

func (opts ForkOptions) validate() error {
	switch {
	case !forkWorkspaceID.MatchString(opts.Source):
		return errors.New("a valid source workspace ID is required")
	case !forkWorkspaceID.MatchString(opts.ID):
		return errors.New("a valid new workspace ID is required")
	case opts.ID == opts.Source:
		return errors.New("a different workspace ID is required")
	case !forkProvider.MatchString(opts.Provider):
		return errors.New("a valid target provider is required")
	case !forkCommitID.MatchString(opts.Commit):
		return errors.New("a full lowercase Git commit ID is required")
	case strings.TrimSpace(opts.Folder) == "" || strings.ContainsRune(opts.Folder, 0):
		return errors.New("a new checkout folder is required")
	}
	return nil
}
