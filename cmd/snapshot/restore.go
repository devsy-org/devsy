package snapshot

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	up "github.com/devsy-org/devsy/cmd/workspace/up"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/snapshot"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

type RestoreCmd struct {
	*flags.GlobalFlags

	WorkspaceID  string
	ProviderName string
}

func NewRestoreCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &RestoreCmd{GlobalFlags: globalFlags}
	restoreCmd := &cobra.Command{
		Use:   "restore [flags] <snapshot-ref>",
		Short: "Restore or transfer a workspace from a snapshot",
		Args:  cobra.ExactArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
			if err != nil {
				return err
			}
			return cmd.Run(cobraCmd.Context(), devsyConfig, args[0])
		},
	}
	cliflags.Add(
		restoreCmd,
		cliflags.String(
			&cmd.WorkspaceID,
			"workspace-id",
			"",
			"Workspace id to restore into (defaults to the snapshot's original workspace id)",
		),
		cliflags.String(
			&cmd.ProviderName,
			"target-provider",
			"",
			"Provider to restore into (defaults to the snapshot's source provider)",
		),
	)
	return restoreCmd
}

// Run reuses the same creation/start path `devsy up` uses
// (pkg/workspace.Resolve plus the agent run), with the workspace's source
// pinned to the snapshot ref and the devcontainer image pinned to the
// snapshot's committed filesystem layer, so the snapshot volume restore
// wired into container setup (cmd/internal/agentcontainer/setup.go) runs
// unchanged.
func (cmd *RestoreCmd) Run(
	ctx context.Context,
	devsyConfig *config.Config,
	snapshotRef string,
) error {
	manifest, err := snapshot.PullManifest(ctx, snapshotRef)
	if err != nil {
		return fmt.Errorf("pull snapshot manifest: %w", err)
	}

	// No devcontainer-hash drift warning here: DevContainerSource is pinned
	// to the snapshot's committed "image:" ref up front, so restore never
	// resolves a devcontainer.json to compare manifest.Annotations[
	// snapshot.AnnotationDevContainerHash] against. Revisit if restore ever
	// gains a mode that resolves a local devcontainer config before pinning
	// the image.
	source, devContainerSource, err := snapshot.RestoreComposition(snapshotRef)
	if err != nil {
		return err
	}

	ws, err := cmd.buildWorkspace(manifest, snapshotRef, devContainerSource)
	if err != nil {
		return err
	}

	if err := checkRestoreTarget(devsyConfig.DefaultContext, ws.ID, snapshotRef); err != nil {
		return err
	}

	runArgs, err := manifest.RunArgs()
	if err != nil {
		return fmt.Errorf("read snapshot run args: %w", err)
	}
	containerEnv, err := manifest.ContainerEnv()
	if err != nil {
		return fmt.Errorf("read snapshot container env: %w", err)
	}
	remoteUser := manifest.RemoteUser()

	log.Infof("restoring snapshot: ref=%s workspaceId=%s", snapshotRef, ws.ID)

	existed := provider.WorkspaceExists(devsyConfig.DefaultContext, ws.ID)
	err = up.RunFromOptions(ctx, cmd.GlobalFlags, up.Options{
		Source:             source,
		Name:               ws.ID,
		Provider:           ws.Provider.Name,
		IDE:                "none",
		DevContainerSource: ws.DevContainerSource,
		RunArgs:            runArgs,
		ContainerEnv:       containerEnv,
		RemoteUser:         remoteUser,
	})
	if err != nil && !existed && provider.WorkspaceExists(devsyConfig.DefaultContext, ws.ID) {
		return removeFailedRestore(ctx, devsyConfig, ws, err)
	}
	return err
}

var deleteWorkspace = workspace.Delete

func removeFailedRestore(
	ctx context.Context,
	devsyConfig *config.Config,
	ws *provider.Workspace,
	cause error,
) error {
	workspaceID := ws.ID
	if isLoopbackRegistry(ws.Source.Snapshot) {
		log.Warn("the snapshot is pulled from inside the workspace, where localhost " +
			"is the workspace itself; use a registry address it can reach")
	}
	log.Warnf("restore failed, removing the incomplete workspace %s", workspaceID)
	if _, err := deleteWorkspace(ctx, workspace.DeleteOptions{
		DevsyConfig: devsyConfig,
		Args:        []string{workspaceID},
		Force:       true,
	}); err != nil {
		return errors.Join(
			cause,
			fmt.Errorf("remove incomplete workspace %s: %w", workspaceID, err),
		)
	}
	return cause
}

func isLoopbackRegistry(snapshotRef string) bool {
	host, _, _ := strings.Cut(snapshotRef, "/")
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

func checkRestoreTarget(contextName, workspaceID, snapshotRef string) error {
	if !provider.WorkspaceExists(contextName, workspaceID) {
		return nil
	}
	existing, err := provider.LoadWorkspaceConfig(contextName, workspaceID)
	if err != nil {
		return fmt.Errorf("load workspace %s: %w", workspaceID, err)
	}
	if existing.Source.Snapshot == snapshotRef {
		return nil
	}
	return fmt.Errorf(
		"workspace %s already exists; pass --workspace-id with a new name or delete it first",
		workspaceID,
	)
}

// devContainerSource is the (already "image:"-prefixed) ref from
// snapshot.RestoreComposition, routing the restored workspace through
// devcontainer.SourceImage (internal/devcontainer/source.go) to run the committed
// image directly instead of rebuilding it.
func (cmd *RestoreCmd) buildWorkspace(
	manifest *snapshot.Manifest, snapshotRef, devContainerSource string,
) (*provider.Workspace, error) {
	workspaceID := cmd.WorkspaceID
	if workspaceID == "" {
		ref, err := snapshot.ParseRef(snapshotRef)
		if err != nil {
			return nil, fmt.Errorf("parse snapshot ref: %w", err)
		}
		workspaceID = ref.WorkspaceID
	}
	providerName := cmd.ProviderName
	if providerName == "" {
		providerName = manifest.Annotations[snapshot.AnnotationSourceProvider]
	}

	return &provider.Workspace{
		ID: workspaceID,
		Source: provider.WorkspaceSource{
			Snapshot: snapshotRef,
		},
		DevContainerSource: devContainerSource,
		Provider: provider.WorkspaceProviderConfig{
			Name: providerName,
		},
		CreationTimestamp: types.Now(),
		LastUsedTimestamp: types.Now(),
	}, nil
}
