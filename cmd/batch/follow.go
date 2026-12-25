package batch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/batch"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/spf13/cobra"
)

const (
	pollInterval    = 30 * time.Second
	defaultWaitTime = 30 * time.Minute
	methodSquash    = "squash"
)

type followCmd struct {
	global  *flags.GlobalFlags
	wait    bool
	timeout time.Duration
	merge   bool
	method  string
	yes     bool
}

type followRow struct {
	URL         string                 `json:"url"`
	PullRequest string                 `json:"pullRequest"`
	State       batch.PullRequestState `json:"state"`
	Blocker     string                 `json:"blocker,omitempty"`
}

func newFollowCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &followCmd{global: globalFlags}
	c := &cobra.Command{
		Use:   "follow <batch-name>",
		Short: "Show the pull requests, and merge them after asking",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return cmd.run(c.Context(), args[0])
		},
	}
	cliflags.Add(c,
		cliflags.Bool(&cmd.wait, names.Wait, false, "Wait until no checks are pending"),
		cliflags.Duration(&cmd.timeout, names.Timeout, defaultWaitTime, "Longest time to wait"),
		cliflags.Bool(&cmd.merge, names.Merge, false, "Merge the pull requests that are ready"),
		cliflags.String(&cmd.method, names.Method, methodSquash,
			"Merge method: squash, merge or rebase"),
		cliflags.Bool(&cmd.yes, names.Yes, false,
			"Merge without asking; pull requests with no checks are skipped"),
	)
	return c
}

func (cmd *followCmd) run(ctx context.Context, name string) error {
	if !slices.Contains([]string{methodSquash, "merge", "rebase"}, cmd.method) {
		return fmt.Errorf("unknown merge method %q", cmd.method)
	}
	s, err := newSession(cmd.global)
	if err != nil {
		return err
	}
	b, unlock, err := s.open(name)
	if err != nil {
		return err
	}
	defer unlock()

	followed, err := cmd.observe(ctx, s.publisher(), b)
	if err != nil {
		return err
	}
	if err := s.printFollowed(os.Stdout, followed); err != nil {
		return err
	}
	if !cmd.merge {
		return nil
	}
	return cmd.mergeReady(ctx, s.publisher(), b, followed)
}

func (cmd *followCmd) observe(
	ctx context.Context, p batch.Publisher, b *batch.Batch,
) ([]batch.Followed, error) {
	ctx, cancel := context.WithTimeout(ctx, cmd.timeout)
	defer cancel()
	for {
		followed, err := p.Follow(ctx, b)
		if err != nil || !cmd.wait || !pending(followed) {
			return followed, err
		}
		_, _ = fmt.Fprintln(os.Stderr, "checks are still running")
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for checks: %w", ctx.Err())
		case <-time.After(pollInterval):
		}
	}
}

func pending(followed []batch.Followed) bool {
	return slices.ContainsFunc(followed, func(f batch.Followed) bool {
		return f.Err == nil && f.State.Checks == batch.ChecksPending
	})
}

func (s *session) printFollowed(w io.Writer, followed []batch.Followed) error {
	rows := make([]followRow, 0, len(followed))
	for _, f := range followed {
		rows = append(rows, followRow{
			URL: f.Repo.URL, PullRequest: f.Repo.PullRequest.URL,
			State: f.State, Blocker: f.Blocker(),
		})
	}
	isJSON, err := s.jsonMode()
	if err != nil {
		return err
	}
	if isJSON {
		return printJSON(w, rows)
	}
	cells := make([][]string, 0, len(rows))
	for _, row := range rows {
		cells = append(cells, []string{
			row.PullRequest, row.State.State, string(row.State.Checks),
			batch.Printable(row.Blocker),
		})
	}
	_, err = fmt.Fprint(w, table.Render(
		[]string{"Pull request", "State", "Checks", "Blocked by"}, cells))
	return err
}

func (cmd *followCmd) mergeReady(
	ctx context.Context, p batch.Publisher, b *batch.Batch, followed []batch.Followed,
) error {
	prompt := newPrompter(cmd.yes)
	var failures []error
	for _, f := range followed {
		if f.Blocker() != "" || (cmd.yes && f.State.Checks == batch.ChecksNone) {
			continue
		}
		question := fmt.Sprintf("Merge %s (checks %s)?", f.Repo.PullRequest.URL, f.State.Checks)
		approved, err := prompt.confirm(ctx, question)
		if err != nil {
			return errors.Join(append(failures, err)...)
		}
		if !approved {
			continue
		}
		if err := p.Merge(ctx, b, f, cmd.method); err != nil {
			failures = append(failures, fmt.Errorf("merge %s: %w", f.Repo.PullRequest.URL, err))
			continue
		}
		_, _ = fmt.Fprintf(os.Stderr, "merged %s\n", f.Repo.PullRequest.URL)
	}
	return errors.Join(failures...)
}
