package goal

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/goal"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/spf13/cobra"
)

func NewBundleCmd(global *flags.GlobalFlags) *cobra.Command {
	var request goal.BundleRequest
	cmd := &cobra.Command{
		Use:   "bundle <repository> <goal-id> --require-commit <commit> --output <file>",
		Short: "Export a verified delivery and its evidence as a private Git bundle",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			mode, err := output.ResolveMode(global.ResultFormat)
			if err != nil {
				return err
			}
			ctx, stop := up.WithSignals(cmd.Context())
			defer stop()
			request.ID = args[1]
			result, err := goal.ExportDelivery(ctx, args[0], request)
			if errors.Is(err, goal.ErrBundleShallowClone) {
				return &clierr.CLIError{Code: "bundle_shallow_clone", Message: err.Error()}
			}
			if err != nil {
				return err
			}
			if mode == output.ModeJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Saved %s and %s for %s to %s\n",
				result.Branch, result.EvidenceRef, result.Commit, result.Path)
			return err
		},
	}
	cmd.Flags().
		StringVar(&request.Commit, "require-commit", "", "Full Git commit ID required for delivery")
	cmd.Flags().
		StringVar(&request.Output, "output", "", "New local Git bundle file, including history and check logs")
	return cmd
}
