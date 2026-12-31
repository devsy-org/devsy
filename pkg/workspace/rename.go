package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/options"
	"github.com/devsy-org/devsy/internal/platform"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	devcontainerconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
)

// RenameOptions holds parameters for renaming a workspace.
type RenameOptions struct {
	DevsyConfig *config.Config
	OldName     string
	NewName     string
}

func moveWorkspace(devsyConfig *config.Config, oldName, newName string) error {
	oldDir, err := provider.GetWorkspaceDir(devsyConfig.DefaultContext, oldName)
	if err != nil {
		return fmt.Errorf("get old workspace dir: %w", err)
	}

	newDir, err := provider.GetWorkspaceDir(devsyConfig.DefaultContext, newName)
	if err != nil {
		return fmt.Errorf("get new workspace dir: %w", err)
	}

	if err := os.Rename(oldDir, newDir); err != nil {
		return fmt.Errorf("rename workspace dir: %w", err)
	}

	return nil
}

// moveWorkspaceContent moves the host-side content dir (contents/<id>) that
// backs the workspace bind mount. It reports whether a dir was moved. The
// content dir is keyed by workspace ID, so leaving it under the old ID makes
// it an orphan that SweepOrphanContentDirs removes on the next delete.
func moveWorkspaceContent(devsyConfig *config.Config, oldName, newName string) (bool, error) {
	oldDir, err := provider.GetWorkspaceContentDir(devsyConfig.DefaultContext, oldName)
	if err != nil {
		return false, fmt.Errorf("get old content dir: %w", err)
	}

	if _, err := os.Lstat(oldDir); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("stat old content dir: %w", err)
	}

	newDir, err := provider.GetWorkspaceContentDir(devsyConfig.DefaultContext, newName)
	if err != nil {
		return false, fmt.Errorf("get new content dir: %w", err)
	}

	if err := os.Rename(oldDir, newDir); err != nil {
		return false, fmt.Errorf("rename content dir: %w", err)
	}

	return true, nil
}

func stopWorkspaceIfRunning(ctx context.Context, wsClient client2.BaseWorkspaceClient) error {
	status, err := wsClient.Status(ctx, client2.StatusOptions{ContainerStatus: true})
	if err != nil {
		return fmt.Errorf("get workspace status: %w", err)
	}

	if status == client2.StatusStopped || status == client2.StatusNotFound {
		return nil
	}

	log.Infof("stopping workspace %s before rename", wsClient.Workspace())
	if err := wsClient.Stop(ctx, client2.StopOptions{}); err != nil {
		return fmt.Errorf("stop workspace before rename: %w", err)
	}

	return nil
}

const defaultContainerWorkspaces = "/workspaces"

var mountTargetKeys = []string{"target", "dst", "destination"}

type pathReplacer struct {
	pairs   [][2]string
	changed bool
}

func newPathReplacer(
	localWorkspaceFolder, oldName, newName string,
) *pathReplacer {
	r := &pathReplacer{}

	if localWorkspaceFolder != "" {
		localParent := strings.TrimSuffix(
			localWorkspaceFolder, filepath.Base(localWorkspaceFolder),
		)
		r.pairs = append(r.pairs, [2]string{
			localParent + oldName,
			localParent + newName,
		})
	}

	return r
}

func (r *pathReplacer) replace(s string) string {
	for _, pair := range r.pairs {
		if strings.Contains(s, pair[0]) {
			s = strings.ReplaceAll(s, pair[0], pair[1])
			r.changed = true
		}
	}
	return s
}

func (r *pathReplacer) applyToMergedConfig(mc *devcontainerconfig.MergedDevContainerConfig) {
	if mc == nil {
		return
	}
	if mc.WorkspaceMount != nil {
		updated := r.replace(*mc.WorkspaceMount)
		mc.WorkspaceMount = &updated
	}
}

// updateWorkspaceResult rewrites workspace_result.json to replace host-side
// references to the old workspace name with the new one.
func updateWorkspaceResult(devsyConfig *config.Config, oldName, newName string) {
	context := devsyConfig.DefaultContext
	result, err := provider.LoadWorkspaceResult(context, newName)
	if err != nil || result == nil {
		return
	}

	var localWSFolder string
	if sc := result.SubstitutionContext; sc != nil {
		localWSFolder = sc.LocalWorkspaceFolder
	}

	r := newPathReplacer(localWSFolder, oldName, newName)

	if sc := result.SubstitutionContext; sc != nil {
		sc.LocalWorkspaceFolder = r.replace(sc.LocalWorkspaceFolder)
		sc.WorkspaceMount = r.replace(sc.WorkspaceMount)
	}
	r.applyToMergedConfig(result.MergedConfig)
	if renameDefaultContainerFolder(result, oldName, newName) {
		r.changed = true
	}

	if !r.changed {
		return
	}

	ws := &provider.Workspace{ID: newName, Context: context}
	if err := provider.SaveWorkspaceResult(ws, result); err != nil {
		log.Warnf("failed to update workspace result after rename: %v", err)
	}
}

func renameDefaultContainerFolder(
	result *devcontainerconfig.Result,
	oldName, newName string,
) bool {
	sc := result.SubstitutionContext
	oldFolder := path.Join(defaultContainerWorkspaces, oldName)
	if sc == nil || oldName == newName || sc.ContainerWorkspaceFolder != oldFolder {
		return false
	}
	if result.MergedConfig != nil && result.MergedConfig.WorkspaceFolder != "" {
		return false
	}
	if hasExplicitWorkspaceMount(result) {
		return false
	}
	newFolder := path.Join(defaultContainerWorkspaces, newName)
	sc.ContainerWorkspaceFolder = newFolder
	sc.WorkspaceMount = retargetMount(sc.WorkspaceMount, oldFolder, newFolder)
	return true
}

func hasExplicitWorkspaceMount(result *devcontainerconfig.Result) bool {
	raw := result.DevContainerConfigWithPath
	if raw == nil || raw.Config == nil || raw.Config.WorkspaceMount == nil {
		return false
	}
	return *raw.Config.WorkspaceMount != ""
}

func retargetMount(mount, oldFolder, newFolder string) string {
	parts := strings.Split(mount, ",")
	for i, part := range parts {
		key, value, ok := strings.Cut(part, "=")
		if ok && value == oldFolder && slices.Contains(mountTargetKeys, key) {
			parts[i] = key + "=" + newFolder
		}
	}
	return strings.Join(parts, ",")
}

func removeContainerForRename(
	ctx context.Context,
	wsConfig *provider.Workspace,
	lookupRunnerID string,
) error {
	helper := &docker.DockerHelper{
		DockerCommand: ResolveDockerCommand(wsConfig, ""),
	}

	labels := devcontainerconfig.GetIDLabels(lookupRunnerID, nil)
	container, err := helper.FindDevContainer(ctx, labels)
	if err != nil {
		return fmt.Errorf("find container: %w", err)
	}
	if container == nil {
		return nil
	}

	log.Warn("removing the container so the renamed workspace can be rebuilt on the next up; " +
		"files changed in the container are lost unless they are in the workspace folder or a volume")
	return helper.Remove(ctx, container.ID)
}

// Rename auto-stops the workspace, deletes the stale container, moves its
// directory and content dir, and clears the old SSH entry. The container is
// rebuilt on the next `up`. Container removal happens before the disk move so
// a failure aborts cleanly with the workspace still intact under its old name.
// The presentation lock is held for the whole operation so a concurrent
// EditPresentation cannot claim the target name or alias between validation
// and the final save.
func Rename(ctx context.Context, opts RenameOptions) error {
	unlock, err := lockPresentation()
	if err != nil {
		return err
	}
	defer unlock()

	wsConfig, err := loadRenameSource(opts)
	if err != nil {
		return err
	}

	wsClient, err := Get(ctx, GetOptions{
		DevsyConfig: opts.DevsyConfig,
		Args:        []string{wsConfig.ID},
		Owner:       platform.AllOwnerFilter,
	})
	if err != nil {
		return fmt.Errorf("get workspace client: %w", err)
	}
	if err := wsClient.Lock(ctx); err != nil {
		return fmt.Errorf("lock workspace: %w", err)
	}
	defer wsClient.Unlock()

	current, err := provider.LoadWorkspaceConfig(opts.DevsyConfig.DefaultContext, opts.OldName)
	if err != nil {
		return fmt.Errorf("reload workspace before rename: %w", err)
	}
	if current.UID != wsConfig.UID || current.UID != wsClient.WorkspaceConfig().UID {
		return fmt.Errorf("workspace %s was replaced before rename", opts.OldName)
	}
	return renameLocked(ctx, opts, wsClient, current)
}

func renameLocked(
	ctx context.Context,
	opts RenameOptions,
	wsClient client2.BaseWorkspaceClient,
	wsConfig *provider.Workspace,
) error {
	if err := checkRenameKeepsFiles(opts.DevsyConfig, wsConfig); err != nil {
		return err
	}
	if err := stopWorkspaceIfRunning(ctx, wsClient); err != nil {
		return err
	}

	lookupRunnerID := devcontainer.GetRunnerIDFromWorkspace(wsConfig)
	if err := removeContainerForRename(ctx, wsConfig, lookupRunnerID); err != nil {
		return fmt.Errorf("remove stale container: %w", err)
	}

	if err := relocateWorkspace(opts, wsConfig); err != nil {
		return err
	}

	updateWorkspaceResult(opts.DevsyConfig, opts.OldName, opts.NewName)

	owner, ownerErr := devssh.NewOwner(wsConfig.Context, wsConfig.UID)
	if ownerErr == nil {
		_ = devssh.RemoveFromConfigForOwner(
			owner,
			opts.OldName,
			wsConfig.SSHConfigPath,
			wsConfig.SSHConfigIncludePath,
		)
	}

	log.Infof("renamed workspace %s to %s", opts.OldName, opts.NewName)
	return nil
}

func loadRenameSource(opts RenameOptions) (*provider.Workspace, error) {
	wsConfig, err := provider.LoadWorkspaceConfig(opts.DevsyConfig.DefaultContext, opts.OldName)
	if err != nil {
		return nil, fmt.Errorf("loading workspace config: %w", err)
	}

	if wsConfig.IsPlatform() {
		return nil, fmt.Errorf(
			"cannot rename platform workspaces; they are managed by the platform",
		)
	}

	if err := ValidateRenameTarget(
		opts.DevsyConfig,
		opts.OldName,
		opts.NewName,
		SSHConfigLocation{
			ConfigPath:  wsConfig.SSHConfigPath,
			IncludePath: wsConfig.SSHConfigIncludePath,
		},
	); err != nil {
		return nil, err
	}

	return wsConfig, nil
}

func checkRenameKeepsFiles(devsyConfig *config.Config, wsConfig *provider.Workspace) error {
	result, err := provider.LoadWorkspaceResult(wsConfig.Context, wsConfig.ID)
	if err != nil {
		return fmt.Errorf("load workspace result: %w", err)
	}
	providerWithOptions, err := FindProvider(devsyConfig, wsConfig.Provider.Name)
	if err != nil {
		return fmt.Errorf("load provider %s: %w", wsConfig.Provider.Name, err)
	}
	agentConfig := options.ResolveAgentConfig(
		devsyConfig, providerWithOptions.Config, wsConfig, nil,
	)
	if local, err := agentConfig.Local.Bool(); err == nil && local {
		return checkLocalRename(wsConfig, agentConfig, result)
	}
	if result == nil {
		return nil
	}
	return fmt.Errorf(
		"cannot rename workspace %s: its files are stored under this name by the %s provider, "+
			"and renaming would leave them behind",
		wsConfig.ID, wsConfig.Provider.Name,
	)
}

func checkLocalRename(
	ws *provider.Workspace,
	cfg provider.ProviderAgentConfig,
	result *devcontainerconfig.Result,
) error {
	if !cfg.IsDockerDriver() || ws.Source.Container != "" {
		return nil
	}
	labels, err := agent.ReadWorkspaceIDLabels(ws, cfg.DataPath)
	if err != nil {
		return fmt.Errorf("read workspace identity before rename: %w", err)
	}
	if len(labels) != 0 || !usesDefaultRenameIdentity(ws, result) {
		return fmt.Errorf(
			"cannot rename a Docker workspace without its default identity; "+
				"use workspace edit %s --display-name <name> instead",
			ws.ID,
		)
	}
	return nil
}

func usesDefaultRenameIdentity(ws *provider.Workspace, result *devcontainerconfig.Result) bool {
	if result == nil || result.ContainerDetails == nil {
		return true
	}
	id := devcontainer.GetRunnerIDFromWorkspace(ws)
	labels := result.ContainerDetails.Config.Labels
	return labels[config.DevcontainerIDLabel] == id && labels[config.DockerWorkspaceIDLabel] != id
}

func relocateWorkspace(opts RenameOptions, wsConfig *provider.Workspace) error {
	movedContent, err := moveWorkspaceContent(opts.DevsyConfig, opts.OldName, opts.NewName)
	if err != nil {
		return fmt.Errorf("moving workspace content: %w", err)
	}

	if err := relocateWorkspaceDir(opts, wsConfig); err != nil {
		if movedContent {
			_, rollbackErr := moveWorkspaceContent(opts.DevsyConfig, opts.NewName, opts.OldName)
			err = errors.Join(err, rollbackErr)
		}
		return err
	}

	return nil
}

func relocateWorkspaceDir(opts RenameOptions, wsConfig *provider.Workspace) error {
	if err := moveWorkspace(opts.DevsyConfig, opts.OldName, opts.NewName); err != nil {
		return fmt.Errorf("moving workspace: %w", err)
	}

	wsConfig.ID = opts.NewName
	wsConfig.Context = opts.DevsyConfig.DefaultContext
	if err := provider.SaveWorkspaceConfig(wsConfig); err != nil {
		wsConfig.ID = opts.OldName
		rollbackErr := moveWorkspace(opts.DevsyConfig, opts.NewName, opts.OldName)
		return errors.Join(err, rollbackErr)
	}

	return nil
}
