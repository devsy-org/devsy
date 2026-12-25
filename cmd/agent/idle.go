package agent

import (
	"context"
	"fmt"
	"os"

	"github.com/devsy-org/devsy/cmd/flags"
	workspaceclient "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
)

const idleShutdownWarning = "Note: the machine of workspace %s shuts itself down when idle. " +
	"A working agent holds it for up to 12 hours; a machine whose Devsy helper is older than " +
	"this feature does not wait, so run 'devsy workspace up' there first.\n"

func shutsDownWhenIdle(ctx context.Context, globalFlags *flags.GlobalFlags, ws string) bool {
	devsyConfig, err := config.LoadConfig(globalFlags.Context, globalFlags.Provider)
	if err != nil {
		return false
	}
	base, err := workspace.Get(ctx, workspace.GetOptions{
		DevsyConfig: devsyConfig, Args: []string{ws}, Owner: globalFlags.Owner,
	})
	if err != nil {
		return false
	}
	full, ok := base.(workspaceclient.WorkspaceClient)
	if !ok {
		return false
	}
	_, info, err := full.AgentInfo(provider.CLIOptions{})
	if err != nil || info == nil {
		return false
	}
	return len(info.Agent.Exec.Shutdown) > 0
}

func warnIdleShutdown(ctx context.Context, globalFlags *flags.GlobalFlags, ws string) {
	if shutsDownWhenIdle(ctx, globalFlags, ws) {
		_, _ = fmt.Fprintf(os.Stderr, idleShutdownWarning, ws)
	}
}
