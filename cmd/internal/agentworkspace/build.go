package agentworkspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/agent"
	"github.com/devsy-org/devsy/pkg/agent/tunnelserver"
	"github.com/devsy-org/devsy/pkg/devcontainer"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspacelogs"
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
		func(workspaceInfo *provider2.AgentWorkspaceInfo) error {
			return deleteWorkspace(ctx, workspaceInfo)
		},
	)
	if err != nil {
		return err
	} else if shouldExit {
		return nil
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

func deleteWorkspace(
	ctx context.Context,
	workspaceInfo *provider2.AgentWorkspaceInfo,
) error {
	err := removeContainer(ctx, workspaceInfo, false)
	if err != nil {
		log.Errorf("Removing container: %v", err)
	}

	if err := keepReplacedContent(workspaceInfo); err != nil {
		return fmt.Errorf("keep the files of the workspace being replaced: %w", err)
	}

	if err := forceRemoveAll(workspaceInfo.Origin); err != nil {
		log.Errorf("remove workspace folder: %v", err)
	}
	return nil
}

func keepReplacedContent(workspaceInfo *provider2.AgentWorkspaceInfo) error {
	content := workspaceInfo.ContentFolder
	keep, err := hasOwnedContent(content, workspaceInfo.Workspace.Source.LocalFolder)
	if err != nil || !keep {
		return err
	}

	contextDir, err := contextDirOf(workspaceInfo.Origin)
	if err != nil {
		return err
	}
	keepDir := filepath.Join(contextDir, "replaced-workspaces")
	if err := os.MkdirAll(keepDir, 0o750); err != nil {
		return err
	}
	target, err := os.MkdirTemp(keepDir, workspaceInfo.Workspace.ID+"-")
	if err != nil {
		return err
	}
	if err := os.Rename(content, filepath.Join(target, "content")); err != nil {
		return err
	}
	log.Warnf(
		"workspace %s on this machine belonged to a different setup and is being replaced. "+
			"Its files were kept in %s",
		workspaceInfo.Workspace.ID, target,
	)
	return nil
}

func hasOwnedContent(content, localFolder string) (bool, error) {
	if content == "" || content == localFolder {
		return false, nil
	}
	entries, err := os.ReadDir(content)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return len(entries) > 0, err
}

func contextDirOf(workspaceDir string) (string, error) {
	for dir := workspaceDir; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if filepath.Base(dir) == "workspaces" {
			return filepath.Dir(dir), nil
		}
	}
	return "", fmt.Errorf("unexpected workspace directory %s", workspaceDir)
}
