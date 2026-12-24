package batch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/spf13/cobra"
)

func newDeleteCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:     "delete <batch-name>",
		Aliases: []string{"rm"},
		Short:   "Delete a batch and any workspaces it left",
		Args:    cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			s, err := newSession(globalFlags)
			if err != nil {
				return err
			}
			return s.delete(c.Context(), args[0])
		},
	}
}

func (s *session) delete(ctx context.Context, name string) error {
	b, unlock, err := s.open(name)
	if err != nil {
		return err
	}
	defer unlock()
	workspaces, err := s.workspaces()
	if err != nil {
		return err
	}
	var failures []error
	for _, repo := range b.Repos {
		var output bytes.Buffer
		if err := workspaces.Delete(ctx, repo.Workspace, &output); err != nil {
			_, _ = os.Stderr.Write(output.Bytes())
			failures = append(failures, fmt.Errorf("delete workspace %s: %w", repo.Workspace, err))
		}
	}
	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	return s.store.Remove(name)
}
