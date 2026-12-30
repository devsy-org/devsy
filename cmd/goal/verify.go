package goal

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/exitcode"
	"github.com/devsy-org/devsy/internal/goal"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/spf13/cobra"
)

type verifyCmd struct {
	requireDelivered bool
	requireCommit    string
	goalID           string
}

func NewVerifyCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	const commitFlag = "require-commit"
	const gitFlag = "from-git"
	var cmd verifyCmd
	c := &cobra.Command{
		Use:   "verify <evidence folder or repository>",
		Short: "Check that the record of an agent run still matches its evidence",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if c.Flags().Changed(commitFlag) && !fullCommitID(cmd.requireCommit) {
				return fmt.Errorf(
					"--%s needs a full Git commit ID (40 or 64 lowercase hex characters)",
					commitFlag,
				)
			}
			if c.Flags().Changed(gitFlag) && cmd.goalID == "" {
				return fmt.Errorf("--%s requires a goal ID", gitFlag)
			}
			return cmd.run(
				c.Context(), args[0],
				resultOutput{out: c.OutOrStdout(), format: globalFlags.ResultFormat},
			)
		},
	}
	c.Flags().
		StringVar(&cmd.goalID, gitFlag, "", "Read this goal's evidence ref from the given local repository")
	c.Flags().BoolVar(&cmd.requireDelivered, "require-delivered", false,
		"Exit 3 if the evidence matches but the goal was not delivered")
	c.Flags().StringVar(&cmd.requireCommit, commitFlag, "",
		"Exit 3 if intact evidence does not show delivery of this full Git commit ID")
	return c
}

func fullCommitID(value string) bool {
	const sha1Length, sha256Length = 40, 64
	return (len(value) == sha1Length || len(value) == sha256Length) && batch.IsObject(value)
}

func (cmd verifyCmd) run(ctx context.Context, dir string, result resultOutput) error {
	mode, err := output.ResolveMode(result.format)
	if err != nil {
		return err
	}
	var verdict goal.Verification
	if cmd.goalID != "" {
		verdict, err = goal.VerifyRef(ctx, dir, cmd.goalID)
	} else {
		verdict, err = goal.Verify(dir)
	}
	if err != nil {
		return err
	}
	code := cmd.verificationExit(verdict)
	if err := cmd.showVerification(result.out, verdict, mode, code); err != nil {
		return err
	}
	if code != exitcode.Success {
		return &clierr.CommandExitError{Code: code}
	}
	return nil
}

func (cmd verifyCmd) verificationExit(verdict goal.Verification) int {
	switch {
	case !verdict.Matches:
		return exitcode.GoalEvidenceMismatch
	case verdict.Outcome != goal.OutcomeDelivered && (cmd.requireDelivered || cmd.requireCommit != ""):
		return exitcode.GoalNotDelivered
	case cmd.requireCommit != "" && verdict.Commit != cmd.requireCommit:
		return exitcode.GoalNotDelivered
	default:
		return exitcode.Success
	}
}

func (cmd verifyCmd) showVerification(
	out io.Writer,
	verdict goal.Verification,
	mode string,
	code int,
) error {
	if mode == output.ModeJSON {
		return json.NewEncoder(out).Encode(verdict)
	}
	switch {
	case code == exitcode.GoalNotDelivered && verdict.Outcome != goal.OutcomeDelivered:
		_, err := fmt.Fprintf(out, "The evidence matches, but the goal was not delivered (%s).\n",
			batch.Printable(verdict.Outcome))
		return err
	case code == exitcode.GoalNotDelivered:
		_, err := fmt.Fprintf(
			out,
			"The evidence matches, but the delivered commit is %q, not the required commit %q.\n",
			batch.Printable(verdict.Commit),
			cmd.requireCommit,
		)
		return err
	case code == exitcode.Success:
		_, err := fmt.Fprintln(out, "The record matches its evidence.")
		return err
	}
	for _, problem := range verdict.Problems {
		if _, err := fmt.Fprintln(out, problem); err != nil {
			return err
		}
	}
	return nil
}
