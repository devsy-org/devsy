package compare

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/compare"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/spf13/cobra"
)

const checkTreeFlag = "require-tree"

func newCheckCmd(global *flags.GlobalFlags) *cobra.Command {
	var command string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "check <name> <candidate> --provider <provider> --test-cmd <command>",
		Short: "Test a saved candidate in a fresh workspace without keeping it",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !validProviderName(global.Provider) || timeout <= 0 {
				return errors.New("supply --provider and a positive --timeout")
			}
			s, err := newSession(global)
			if err != nil {
				return err
			}
			ctx, stop := up.WithSignals(cmd.Context())
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			cmd.SetContext(ctx)
			return s.check(cmd, args, command)
		},
	}
	cmd.Flags().
		String(checkTreeFlag, "", "Run only if this candidate still has the reviewed Git tree")
	cliflags.Add(
		cmd,
		cliflags.String(&command, names.TestCmd, "", "Command to run on the saved change"),
		cliflags.Duration(
			&timeout,
			names.Timeout,
			compare.DefaultTimeout,
			"Time limit for startup and check",
		),
	)
	return cmd
}

func (s *session) check(cmd *cobra.Command, args []string, command string) error {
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
	if err := checkReviewedTree(cmd, candidate); err != nil {
		return err
	}
	runner, err := s.runner()
	if err != nil {
		return err
	}
	result, err := runner.Check(cmd.Context(), c, candidate, compare.CheckRequest{
		Provider: s.flags.Provider, Command: command, Log: cmd.ErrOrStderr(),
	})
	if result == nil {
		return err
	}
	if isJSON {
		return errors.Join(err, printJSON(cmd.OutOrStdout(), result))
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s passed on %s (tree %s).\n",
		result.Candidate, result.Provider, result.Tree)
	return err
}

func checkReviewedTree(cmd *cobra.Command, candidate *compare.Candidate) error {
	if !cmd.Flags().Changed(checkTreeFlag) {
		return nil
	}
	tree, err := cmd.Flags().GetString(checkTreeFlag)
	if err != nil {
		return err
	}
	if (len(tree) != 40 && len(tree) != 64) || !batch.IsObject(tree) {
		return errors.New("--require-tree needs a full Git tree ID from comparison status")
	}
	if candidate.Unsaved || candidate.Tree != tree {
		return errors.New("saved candidate no longer matches the requested tree; review it again")
	}
	return nil
}
