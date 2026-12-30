package compare

import (
	"fmt"

	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/spf13/cobra"
)

func newExportCmd(global *flags.GlobalFlags) *cobra.Command {
	var path string
	cmd := &cobra.Command{
		Use:   "export <name> <candidate> --output <file>",
		Short: "Save a candidate as a binary Git patch without creating a branch",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := newSession(global)
			if err != nil {
				return err
			}
			return s.exportPatch(cmd, args, path)
		},
	}
	cliflags.Add(cmd, cliflags.String(&path, names.Output, "", "New file to write the patch to"))
	_ = cmd.MarkFlagRequired(names.Output)
	return cmd
}

func (s *session) exportPatch(cmd *cobra.Command, args []string, path string) error {
	isJSON, err := s.jsonMode()
	if err != nil {
		return err
	}
	c, unlock, err := s.open(args[0])
	if err != nil {
		return err
	}
	defer unlock()
	candidate, err := c.Candidate(args[1])
	if err != nil {
		return err
	}
	patch, err := s.store.Export(cmd.Context(), c, candidate, path)
	if err != nil {
		return err
	}
	if isJSON {
		return printJSON(cmd.OutOrStdout(), patch)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Wrote %q. Apply it to base %s to reproduce tree %s.\n",
		patch.Path, patch.Base, patch.Tree)
	return err
}
