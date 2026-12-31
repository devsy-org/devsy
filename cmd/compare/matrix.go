package compare

import (
	"context"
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

type MatrixSelection struct {
	Name      string
	Candidate string
	Tree      string
}

func newMatrixCmd(global *flags.GlobalFlags) *cobra.Command {
	var req compare.MatrixRequest
	var selection MatrixSelection
	cmd := &cobra.Command{
		Use:   "matrix <name> <candidate> --require-tree <tree> --target-provider <provider> --test-cmd <command>",
		Short: "Check the reviewed tree on each requested provider without running the writer",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := newSession(global)
			if err != nil {
				return err
			}
			selection.Name, selection.Candidate = args[0], args[1]
			return s.showMatrixRun(cmd, selection, req)
		},
	}
	cmd.Flags().
		StringVar(&selection.Tree, requireTreeFlag, "", "Full tree ID of the reviewed change")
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

func (s *session) showMatrixRun(
	cmd *cobra.Command, selection MatrixSelection, req compare.MatrixRequest,
) error {
	isJSON, err := s.jsonMode()
	if err != nil {
		return err
	}
	ctx, stop := up.WithSignals(cmd.Context())
	defer stop()
	result, err := s.matrix(ctx, selection, req)
	if result == nil {
		return err
	}
	if isJSON {
		return errors.Join(err, printJSON(cmd.OutOrStdout(), result))
	}
	return errors.Join(err, showMatrix(cmd, result))
}

func RunMatrix(
	ctx context.Context,
	global *flags.GlobalFlags,
	selection MatrixSelection,
	req compare.MatrixRequest,
) (*compare.MatrixResult, error) {
	s, err := newSession(global)
	if err != nil {
		return nil, err
	}
	return s.matrix(ctx, selection, req)
}

func (s *session) matrix(
	ctx context.Context, selection MatrixSelection, req compare.MatrixRequest,
) (*compare.MatrixResult, error) {
	if err := s.checkTargets(req.Providers); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, unlock, err := s.open(selection.Name)
	if err != nil {
		return nil, err
	}
	defer unlock()
	candidate, err := c.Candidate(selection.Candidate)
	if err != nil {
		return nil, err
	}
	if err := requireCandidateTree(candidate, selection.Tree); err != nil {
		return nil, err
	}
	runner, err := s.runner()
	if err != nil {
		return nil, err
	}
	return runner.Matrix(ctx, c, candidate, req)
}

func (s *session) checkTargets(targets []string) error {
	if len(targets) == 0 || len(targets) > compare.MaxCandidates {
		return fmt.Errorf("specify between 1 and %d target providers", compare.MaxCandidates)
	}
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

func matrixVerdict(target compare.TargetResult) string {
	verdict := "not run"
	if target.Ran {
		verdict = string(target.Outcome)
	}
	switch target.Reason {
	case compare.MatrixReasonPreparation:
		verdict += ": preparation failed; rerun with 'devsy agent compare check' on this provider for setup output"
	case compare.MatrixReasonCommand:
		verdict = "command failed"
	case compare.MatrixReasonCanceled:
		verdict += ": canceled"
	case compare.MatrixReasonTimeout:
		verdict += ": timed out"
	}
	if target.CleanupFailed {
		verdict += "; workspace cleanup failed"
	}
	return verdict
}

func showMatrix(cmd *cobra.Command, result *compare.MatrixResult) error {
	out := cmd.OutOrStdout()
	for _, target := range result.Targets {
		if _, err := fmt.Fprintf(
			out,
			"%s: %s (tree %s)\n",
			target.Provider,
			matrixVerdict(target),
			result.Tree,
		); err != nil {
			return err
		}
	}
	return nil
}
