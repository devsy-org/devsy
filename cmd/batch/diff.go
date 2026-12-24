package batch

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/spf13/cobra"
)

type repoDiff struct {
	URL    string       `json:"url"`
	Status batch.Status `json:"status"`
	Diff   string       `json:"diff"`
}

func newDiffCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "diff <batch-name>",
		Short: "Show the diff of each repository",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := newSession(globalFlags)
			if err != nil {
				return err
			}
			return s.printDiffs(c.Context(), args[0])
		},
	}
}

func (s *session) printDiffs(ctx context.Context, name string) error {
	b, unlock, err := s.open(name)
	if err != nil {
		return err
	}
	defer unlock()
	isJSON, err := s.jsonMode()
	if err != nil {
		return err
	}
	diffs, err := s.diffs(ctx, b)
	if err != nil {
		return err
	}
	if isJSON {
		return printJSON(os.Stdout, diffs)
	}
	for _, diff := range diffs {
		if err := writeDiff(os.Stdout, diff); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) diffs(ctx context.Context, b *batch.Batch) ([]repoDiff, error) {
	diffs := []repoDiff{}
	for _, repo := range b.Repos {
		diff, err := s.publisher().Diff(ctx, b, repo)
		if err != nil {
			return nil, err
		}
		if diff != "" {
			diffs = append(diffs, repoDiff{URL: repo.URL, Status: repo.Status, Diff: diff})
		}
	}
	return diffs, nil
}

func writeDiff(w io.Writer, diff repoDiff) error {
	_, err := fmt.Fprintf(w, "=== %s (%s)\n%s\n\n", diff.URL, diff.Status, diff.Diff)
	return err
}
