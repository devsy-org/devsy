package workspace

import (
	"context"
	"errors"
	"fmt"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
)

func (cmd *ExecCmd) checkSetup(
	ctx context.Context,
	cfg *config.Config,
	ws client.BaseWorkspaceClient,
) error {
	if cmd.setup.Run == "" {
		return nil
	}
	logs := &LogsCmd{GlobalFlags: cmd.GlobalFlags}
	logs.RunID = cmd.setup.Run
	target, err := logs.resolveTarget(cfg, []string{cmd.WorkspaceName})
	if err != nil {
		return err
	}
	if target.uid == "" || target.uid != ws.WorkspaceConfig().UID {
		return errors.New("setup run requires the same saved workspace")
	}
	verdict, err := target.verdict(ctx, cmd.setup.Run, cmd.setup.Timeout)
	if err != nil {
		return fmt.Errorf("check required setup: %w", err)
	}
	if !verdict.Passed {
		inspect := shellescape.QuoteCommand([]string{
			config.BinaryName,
			cmdWorkspace,
			"setup-status",
			cmd.WorkspaceName,
			setupRunFlag,
			verdict.RunID,
			names.Flag(names.Context),
			cfg.DefaultContext,
		})
		return fmt.Errorf("setup run %s has not passed; inspect with: %s", verdict.RunID, inspect)
	}
	return nil
}
