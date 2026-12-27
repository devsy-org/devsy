package agentworkspace

import (
	"context"
	"fmt"
	"os"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/agent/tunnelserver"
	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/spf13/cobra"
)

// BuildCmd holds the cmd flags.
type BuildCmd struct {
	*flags.GlobalFlags

	WorkspaceInfo string
}

// NewBuildCmd creates a new command.
func NewBuildCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &BuildCmd{GlobalFlags: flags}
	return newWorkspaceInfoCmd("build", "Builds a devcontainer", &cmd.WorkspaceInfo, cmd.Run)
}

// Run runs the command logic.
func (cmd *BuildCmd) Run(ctx context.Context) error {
	// write workspace info
	shouldExit, workspaceInfo, err := agent.WriteWorkspaceInfoAndDeleteOld(
		cmd.WorkspaceInfo,
		func(replaced, replacement *provider2.AgentWorkspaceInfo) error {
			return deleteWorkspace(ctx, replaced, replacement)
		},
	)
	if err != nil {
		return err
	} else if shouldExit {
		return nil
	}

	if err := refuseLimitedComposeBuild(ctx, workspaceInfo); err != nil {
		return err
	}

	// make sure daemon does shut us down while we are doing things
	agent.CreateWorkspaceBusyFile(workspaceInfo.Origin)
	defer agent.DeleteWorkspaceBusyFile(workspaceInfo.Origin)

	// initialize the workspace
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	tunnelClient, credentialsDir, err := initWorkspace(cancelCtx, initWorkspaceParams{
		workspaceInfo:       workspaceInfo,
		debug:               log.DebugEnabled(),
		shouldInstallDaemon: false,
	})
	if err != nil {
		return err
	} else if credentialsDir != "" {
		defer func() {
			_ = os.RemoveAll(credentialsDir)
		}()
	}

	runner, err := CreateRunner(cancelCtx, workspaceInfo)
	if err != nil {
		return err
	}

	run := startProviderRun(workspaceInfo, nil)
	hop := tunnelserver.NewSetupLogHop(cancelCtx, tunnelserver.HopOptions{
		Session: run, Upstream: tunnelClient,
	})
	defer hop.Close()
	_, err = tunnelserver.ReportResult(
		cancelCtx,
		tunnelClient,
		func(ctx context.Context) (*config2.Result, error) {
			buildErr := buildAndPushImages(run.Context(ctx), runner, workspaceInfo)
			run.Finish(buildErr, false)
			// Drain before the result is reported and the temporary workspace
			// is removed; an incomplete drain only marks capture partial.
			if !hop.Flush(ctx) && run != nil {
				_ = run.Store.AddCondition(run.RunID, workspacelogs.ConditionInterrupted)
			}
			return nil, buildErr
		},
	)
	return err
}

func buildAndPushImages(
	ctx context.Context,
	runner devcontainer.Runner,
	workspaceInfo *provider2.AgentWorkspaceInfo,
) error {
	// if there is no platform specified, we use empty to let
	// the builder find out itself.
	platforms := workspaceInfo.CLIOptions.Platforms
	if len(platforms) == 0 {
		platforms = []string{""}
	}

	for _, platform := range platforms {
		// build the image
		imageName, err := runner.Build(ctx, provider2.BuildOptions{
			CLIOptions:      workspaceInfo.CLIOptions,
			RegistryCache:   workspaceInfo.RegistryCache,
			Platform:        platform,
			ExportCache:     true,
			NoBuild:         workspaceInfo.CLIOptions.NoBuild,
			PushDuringBuild: workspaceInfo.CLIOptions.PushDuringBuild,
		})
		if err != nil {
			return fmt.Errorf("build: %w", err)
		}

		if workspaceInfo.CLIOptions.SkipPush {
			log.Infof("done building image %s", imageName)
		} else {
			log.Infof("done building and pushing image %s", imageName)
		}
	}

	return nil
}

func refuseLimitedComposeBuild(ctx context.Context, info *provider2.AgentWorkspaceInfo) error {
	project, err := existingComposeLimit(ctx, info)
	if err != nil {
		return err
	}
	if project != "" {
		return netlimit.ErrLimitedComposeChange
	}
	return nil
}

func deleteWorkspace(
	ctx context.Context,
	replaced, replacement *provider2.AgentWorkspaceInfo,
) error {
	project, err := devcontainer.DetectLocalComposeLimit(ctx, replaced)
	if err != nil {
		return err
	}
	if project != "" {
		return netlimit.ErrLimitedComposeChange
	}
	err = removeContainer(ctx, replaced, false)
	if err != nil {
		log.Errorf("Removing container: %v", err)
	}

	return removeReplacedFolder(replaced, replacement)
}
