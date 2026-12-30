package compare

import (
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/compare"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/spf13/cobra"
)

func newMatrixCmd(global *flags.GlobalFlags) *cobra.Command {
	var req compare.MatrixRequest
	cmd := &cobra.Command{
		Use:   "matrix <name> <candidate> --require-tree <tree> --target-provider <provider> --test-cmd <command>",
		Short: "Check the reviewed tree on each requested provider without running the writer",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := newSession(global)
			if err != nil {
				return err
			}
			if err := s.checkTargets(req.Providers); err != nil {
				return err
			}
			return s.runMatrix(cmd, args, req)
		},
	}
	cmd.Flags().String(requireTreeFlag, "", "Full tree ID of the reviewed change")
	_ = cmd.MarkFlagRequired(requireTreeFlag)
	cliflags.Add(
		cmd,
		cliflags.StringArray(
			&req.Providers,
			"target-provider",
			nil,
			"Provider for a fresh test workspace (repeatable)",
		),
		cliflags.String(&req.Command, names.TestCmd, "", "Command to run on each provider"),
		cliflags.Int(&req.Parallel, names.Parallel, 2, "Maximum number of simultaneous checks"),
		cliflags.Duration(
			&req.Timeout,
			names.Timeout,
			compare.DefaultTimeout,
			"Time limit for each startup and check",
		),
	)
	return cmd
}

func (s *session) runMatrix(cmd *cobra.Command, args []string, req compare.MatrixRequest) error {
	isJSON, err := s.jsonMode()
	if err != nil {
		return err
	}
	c, unlock, err := s.open(args[0])
	if err != nil {
		return err
	}
	defer unlock()
	candidate, err := reviewedCandidate(cmd, c, args[1])
	if err != nil {
		return err
	}
	runner, err := s.runner()
	if err != nil {
		return err
	}
	ctx, stop := up.WithSignals(cmd.Context())
	defer stop()
	result, err := runner.Matrix(ctx, c, candidate, req)
	if result == nil {
		return err
	}
	if isJSON {
		return errors.Join(err, printJSON(cmd.OutOrStdout(), result))
	}
	return errors.Join(err, showMatrix(cmd, result))
}

func (s *session) checkTargets(targets []string) error {
	pm := config.NewReadOnlyPathManager()
	cfg, err := config.LoadConfigWithPathManager(pm, s.context, "")
	if err != nil {
		return err
	}
	for _, target := range targets {
		if !validProviderName(target) {
			return errors.New("invalid target provider name")
		}
		entry := cfg.Current().Providers[target]
		if entry == nil || !entry.Initialized {
			return fmt.Errorf("target provider %q is not initialized", target)
		}
		if _, err := provider.LoadProviderConfigWithPathManager(pm, s.context, target); err != nil {
			return fmt.Errorf("load target provider %q: %w", target, err)
		}
	}
	return nil
}

func showMatrix(cmd *cobra.Command, result *compare.MatrixResult) error {
	out := cmd.OutOrStdout()
	for _, target := range result.Targets {
		if _, err := fmt.Fprintf(
			out,
			"%s: ran=%t passed=%t (tree %s)\n",
			target.Provider,
			target.Ran,
			target.Passed,
			result.Tree,
		); err != nil {
			return err
		}
	}
	return nil
}
