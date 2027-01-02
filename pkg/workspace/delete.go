package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/devsy-org/devsy/internal/activity"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/ide/opener"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/platform"
	progress "github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/workspaceaddress"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
)

// DeleteOptions holds the parameters for deleting a workspace.
type DeleteOptions struct {
	DevsyConfig    *config.Config
	Args           []string
	Client         client2.BaseWorkspaceClient
	IgnoreNotFound bool
	Force          bool
	ClientDelete   client2.DeleteOptions
	Owner          platform.OwnerFilter
	StillWanted    func() error
	quiescer       UpTaskQuiescer
}

// Delete deletes a workspace, handling imported workspaces, single-machine
// cleanup, and force-deletion of broken workspaces. When the workspace is
// running it is stopped first so callers see a predictable
// running -> stopped -> deleted lifecycle, and any detached browser tunnel
// helper is reaped so its host ports do not outlive the workspace.
func Delete(ctx context.Context, opts DeleteOptions) (string, error) {
	client := opts.Client
	if client == nil {
		loaded, err := loadDeleteClient(ctx, opts)
		if err != nil {
			return handleDeleteLoadError(ctx, opts, err)
		}
		client = loaded
	}
	deleted := client.WorkspaceConfig()
	id, err := quiesceAndDelete(ctx, client, opts)
	activity.Record(activity.WorkspaceDelete, deleted, err, activity.Detail{})
	return id, err
}

func quiesceAndDelete(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	opts DeleteOptions,
) (string, error) {
	quiesceIfWanted := func() error {
		return GuardedQuiesce{
			Context:     client.Context(),
			WorkspaceID: client.Workspace(),
			StillWanted: opts.StillWanted,
			Quiesce:     opts.quiesce,
		}.Run(ctx)
	}

	// A surviving detached up worker can recreate resources during or after
	// the delete, so quiescence failure blocks even a forced delete.
	if err := quiesceIfWanted(); err != nil {
		return "", err
	}

	if isImportedLocalDelete(opts, client) {
		return deleteImportedLocal(ctx, client, opts, quiesceIfWanted)
	}

	unlock, status, err := checkBeforeDelete(ctx, client, opts)
	if err != nil {
		return "", err
	}
	// Released early on the success path, so it must not unlock twice.
	unlock = sync.OnceFunc(unlock)
	defer unlock()

	// Re-scan under the lock: a task may have become visible while lock
	// acquisition waited.
	if err := quiesceIfWanted(); err != nil {
		return "", err
	}

	if err := requireLimitReachable(ctx, client, opts); err != nil {
		return "", err
	}

	if err := stopIfRunning(ctx, client, status); err != nil {
		return "", err
	}
	opener.KillBrowserTunnel(client.Context(), client.Workspace())
	workspaceaddress.Unpublish(client.Context(), client.Workspace())

	id, err := removeWorkspaceResources(ctx, client, opts)
	if err != nil {
		return id, err
	}
	// Rename takes the presentation lock and then this workspace lock. The sweep
	// below takes the presentation lock, so holding the workspace lock across it
	// is an AB-BA deadlock. The record is gone and the sweep only touches
	// orphan dirs, so the workspace lock is not needed.
	unlock()
	return id, cleanupDeletedWorkspaceFiles(ctx, opts)
}

func limitsOf(client client2.BaseWorkspaceClient) *netlimit.State {
	limits, err := netlimit.Load(client.Context(), client.Workspace())
	if err != nil {
		log.Warnf("read workspace limits: %v", err)
	}
	return limits
}

// requireLimitReachable keeps a delete from losing track of a proxy that holds
// the user's keys on another machine.
func requireLimitReachable(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	opts DeleteOptions,
) error {
	limits := limitsOf(client)
	if opts.Force || opts.ClientDelete.Force || limits == nil || !limits.Remote {
		return nil
	}
	_, err := DockerFor(client, limits).Run(ctx, nil, "version", "--format", "{{.Server.Version}}")
	if err != nil {
		return fmt.Errorf(
			"cannot reach Docker on the other machine to remove the proxy that holds your keys; "+
				"start the machine and delete again, or use --force to leave the proxy there: %w", err)
	}
	return nil
}

func discardLimits(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	limits *netlimit.State,
) {
	if limits == nil {
		return
	}
	if limits.Sandbox {
		if err := StopLimitProxy(ctx, limits.UID); err != nil {
			log.Warnf("stop the network proxy: %v", err)
		}
		return
	}
	if err := netlimit.Discard(ctx, DockerFor(client, limits), limits); err != nil {
		log.Warnf("remove the workspace's network proxy%s: %v", keysLeftBehind(limits), err)
	}
}

func keysLeftBehind(limits *netlimit.State) string {
	if !limits.Remote {
		return ""
	}
	return fmt.Sprintf(
		" (it may still be on the other machine with your keys; remove container %s and network %s there)",
		limits.Sidecar(),
		limits.Network(),
	)
}

func loadDeleteClient(
	ctx context.Context,
	opts DeleteOptions,
) (client2.BaseWorkspaceClient, error) {
	var client client2.BaseWorkspaceClient
	err := progress.RunStep(
		ctx,
		progress.PhaseDeletingWorkspace,
		"Loading workspace",
		func(ctx context.Context) error {
			var err error
			client, err = Get(
				ctx,
				GetOptions{DevsyConfig: opts.DevsyConfig, Args: opts.Args, Owner: opts.Owner},
			)
			return err
		},
	)
	return client, err
}

// deleteImportedLocal unlinks an imported workspace and revokes its remote
// access. The import keeps the exported UID, so grants left behind would match
// again on a re-import of the same export.
func deleteImportedLocal(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	opts DeleteOptions,
	quiesce func() error,
) (string, error) {
	unlock, err := lockWorkspace(ctx, client)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := quiesce(); err != nil {
		return "", err
	}

	limits, err := liftImportedLimits(ctx, client, opts)
	if err != nil {
		return "", err
	}
	opener.KillBrowserTunnel(client.Context(), client.Workspace())
	workspaceaddress.Unpublish(client.Context(), client.Workspace())
	id, err := removeImportedLocalWorkspace(ctx, client, opts)
	if err != nil {
		return id, err
	}
	revokeGatewayAccess(ctx, client)
	discardLimits(ctx, client, limits)

	return id, nil
}

func liftImportedLimits(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	opts DeleteOptions,
) (*netlimit.State, error) {
	limits := limitsOf(client)
	if limits == nil {
		return nil, nil //nolint:nilnil // no state means there is nothing to remove
	}
	if err := LiftLimit(ctx, client, limits); err != nil {
		if !opts.Force {
			return nil, fmt.Errorf("remove the workspace's limit: %w", err)
		}
		log.Warnf("remove the workspace's limit: %v", err)
	}
	return limits, nil
}

func removeImportedLocalWorkspace(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	opts DeleteOptions,
) (string, error) {
	var id string
	err := progress.RunStep(
		ctx,
		progress.PhaseDeletingWorkspace,
		"Removing local workspace",
		func(context.Context) error {
			var err error
			id, _, err = deleteImportedWorkspace(client, opts)
			return err
		},
	)
	return id, err
}

func discardManagedLimits(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	limits *netlimit.State,
) {
	if limits != nil && limits.ComposeProject() != "" {
		project := netlimit.Compose{
			Docker:  DockerFor(client, limits),
			Project: limits.ComposeProject(),
		}
		if err := project.RequireEmpty(ctx); err != nil {
			log.Warnf("keeping the workspace's network proxy: %v", err)
			return
		}
	}
	discardLimits(ctx, client, limits)
}

func removeWorkspaceResources(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	opts DeleteOptions,
) (string, error) {
	limits := limitsOf(client)
	var id string
	err := progress.RunStep(
		ctx,
		progress.PhaseDeletingWorkspace,
		"Removing workspace resources",
		func(ctx context.Context) error {
			var err error
			id, err = deleteWorkspace(ctx, client, opts)
			return err
		},
	)
	if err != nil {
		revokeIfRecordRemoved(ctx, client)
		if recordRemoved(client.Context(), client.Workspace()) {
			discardManagedLimits(ctx, client, limits)
		}
		return id, err
	}
	revokeGatewayAccess(ctx, client)
	discardManagedLimits(ctx, client, limits)
	return id, nil
}

func cleanupDeletedWorkspaceFiles(ctx context.Context, opts DeleteOptions) error {
	return progress.RunStep(
		ctx,
		progress.PhaseDeletingWorkspace,
		"Cleaning local files",
		func(context.Context) error {
			sweepOrphansUnderLock(opts.DevsyConfig.DefaultContext)
			return nil
		},
	)
}

// sweepOrphansUnderLock runs the orphan sweeps while holding the presentation
// lock that Rename holds across its content and workspace dir moves. Without
// it a sweep can see the renamed content dir before its workspace dir has
// moved and delete uncommitted files. The sweep is best-effort, so a lock
// failure skips it instead of failing a delete that already succeeded.
func sweepOrphansUnderLock(contextName string) {
	err := WithPresentationLock(func() error {
		SweepOrphanWorkspaceDirs(contextName)
		SweepOrphanContentDirs(contextName)
		return nil
	})
	if err != nil {
		log.Warnf("skip orphan sweep: %v", err)
	}
}

func stopIfRunning(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	status client2.Status,
) error {
	if status != client2.StatusRunning {
		return nil
	}

	if err := progress.RunStep(
		ctx,
		progress.PhaseStoppingWorkspace,
		"Stopping before deletion",
		func(ctx context.Context) error {
			return client.Stop(ctx, client2.StopOptions{})
		},
	); err != nil {
		if errors.Is(err, clientimplementation.ErrAttachmentStop) {
			return err
		}
		log.Debugf("stop workspace before delete failed, proceeding: %v", err)
	}
	return nil
}

// checkBeforeDelete acquires the workspace lock and returns its status and an
// unlock function. Force skips the status check, not the lock.
func checkBeforeDelete(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	opts DeleteOptions,
) (func(), client2.Status, error) {
	unlock, err := lockWorkspace(ctx, client)
	if err != nil {
		return nil, "", err
	}

	force := opts.Force || opts.ClientDelete.Force
	if force {
		return unlock, "", nil
	}

	var status client2.Status
	err = progress.RunStep(
		ctx,
		progress.PhaseDeletingWorkspace,
		"Checking workspace status",
		func(ctx context.Context) error {
			var err error
			status, err = client.Status(ctx, client2.StatusOptions{})
			return err
		},
	)
	if err != nil {
		unlock()
		return nil, "", err
	}

	if err := checkDeleteStatus(ctx, client, status, opts); err != nil {
		unlock()
		return nil, "", err
	}

	return unlock, status, nil
}

func checkDeleteStatus(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	state client2.Status,
	opts DeleteOptions,
) error {
	if state != client2.StatusNotFound || opts.IgnoreNotFound || opts.ClientDelete.IgnoreNotFound {
		return nil
	}
	project, err := DetectComposeLimit(ctx, client)
	if err != nil || project != "" {
		return err
	}
	return fmt.Errorf("workspace not found, use --force to delete anyway")
}

func lockWorkspace(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
) (func(), error) {
	if err := progress.RunStep(
		ctx,
		progress.PhaseDeletingWorkspace,
		"Waiting for workspace lock",
		client.Lock,
	); err != nil {
		return nil, err
	}

	return client.Unlock, nil
}

func hasWorkspaceRecord(contextName, workspaceID string) bool {
	workspaceDir, err := providerpkg.GetWorkspaceDir(contextName, workspaceID)
	if err != nil {
		return false
	}

	_, err = os.Stat(filepath.Join(workspaceDir, providerpkg.WorkspaceConfigFile))

	return !errors.Is(err, os.ErrNotExist)
}

// handleDeleteLoadError handles the case where the workspace client could not
// be loaded. It either force-deletes the folder or returns the original error.
func handleDeleteLoadError(
	ctx context.Context,
	opts DeleteOptions,
	loadErr error,
) (string, error) {
	if len(opts.Args) == 0 {
		return "", fmt.Errorf(
			"failed to load workspace: %w, "+
				"specify the workspace id to delete, e.g. 'devsy workspace delete my-workspace --force'",
			loadErr,
		)
	}

	lookup := LookupOptions{Args: opts.Args, Owner: opts.Owner}
	found, err := findWorkspace(ctx, opts.DevsyConfig, lookup)
	if err != nil {
		return "", err
	}

	if found == nil {
		id := ensureWorkspaceID(lookup.Args, lookup.ID)
		if hasWorkspaceRecord(opts.DevsyConfig.DefaultContext, id) {
			return deleteUnreadableWorkspace(ctx, opts, id)
		}

		if opts.IgnoreNotFound {
			return "", nil
		}

		return "", clierr.NewWorkspaceNotFound(
			fmt.Sprintf("workspace %s not found", opts.Args[0]),
		)
	}

	if !opts.Force {
		log.Errorf(
			"failed to load workspace, use --force to delete anyway",
		)

		return "", loadErr
	}

	return forceDeleteFolder(ctx, opts, found.ID)
}

func deleteUnreadableWorkspace(
	ctx context.Context,
	opts DeleteOptions,
	id string,
) (string, error) {
	_, loadErr := providerpkg.LoadWorkspaceConfig(opts.DevsyConfig.DefaultContext, id)
	if opts.Force && loadErr != nil {
		return forceDeleteFolder(ctx, opts, id)
	}
	return "", fmt.Errorf("workspace %s exists but could not be loaded", id)
}

// deleteWorkspaceFolder is a seam so a test can fail the cleanup after the
// record is gone.
var deleteWorkspaceFolder = clientimplementation.DeleteWorkspaceFolder

// forceDeleteFolder removes the workspace folder when the workspace client
// cannot be loaded and --force is set.
func forceDeleteFolder(
	ctx context.Context,
	opts DeleteOptions,
	workspaceID string,
) (string, error) {
	log.Errorf("error retrieving workspace, force-deleting folder")

	if err := opts.quiesce(ctx, workspaceID); err != nil {
		return "", err
	}

	// The record holds the UID the gateway keys grants on, so read it before
	// the folder goes. A record that cannot be read leaves the UID empty; the
	// revoke then matches the grants by context and workspace ID.
	contextName := opts.DevsyConfig.DefaultContext
	uid := ""
	if ws, err := providerpkg.LoadWorkspaceConfig(contextName, workspaceID); err == nil {
		uid = ws.UID
	}

	opener.KillBrowserTunnel(contextName, workspaceID)
	workspaceaddress.Unpublish(contextName, workspaceID)
	err := deleteWorkspaceFolder(
		clientimplementation.DeleteWorkspaceFolderParams{
			Context:     contextName,
			WorkspaceID: workspaceID,
		},
	)
	if err != nil {
		// Record removal comes before content cleanup, so a late failure can
		// leave the record gone while its grants are still enabled.
		if recordRemoved(contextName, workspaceID) {
			revokeGatewayAccessByUID(ctx, contextName, uid, workspaceID)
		}
		return "", err
	}
	revokeGatewayAccessByUID(ctx, contextName, uid, workspaceID)

	log.Infof("deleted workspace %s", workspaceID)

	return workspaceID, nil
}

// deleteImportedWorkspace removes only the local folder for imported
// workspaces when --force is not set. The bool return indicates whether
// the delete was handled (caller should return).
func deleteImportedWorkspace(
	client client2.BaseWorkspaceClient,
	opts DeleteOptions,
) (string, bool, error) {
	wsCfg := client.WorkspaceConfig()
	if opts.Force || !wsCfg.Imported {
		return "", false, nil
	}

	err := clientimplementation.DeleteWorkspaceFolder(
		clientimplementation.DeleteWorkspaceFolderParams{
			Context:              opts.DevsyConfig.DefaultContext,
			WorkspaceID:          client.Workspace(),
			SSHConfigPath:        wsCfg.SSHConfigPath,
			SSHConfigIncludePath: wsCfg.SSHConfigIncludePath,
		},
	)
	if err != nil {
		return "", true, err
	}

	log.Infof(
		"skipped remote deletion of workspace %s, use --force to delete remotely",
		client.Workspace(),
	)

	return client.Workspace(), true, nil
}

// deleteWorkspace handles single-machine cleanup and the actual workspace
// deletion.
func deleteWorkspace(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	opts DeleteOptions,
) (string, error) {
	wasDeleted, err := deleteSingleMachine(ctx, client, opts)
	if err != nil {
		return "", err
	}
	if wasDeleted {
		return client.Workspace(), nil
	}

	if err := client.Delete(ctx, opts.ClientDelete); err != nil {
		return "", err
	}

	return client.Workspace(), nil
}

// deleteSingleMachine deletes the underlying machine when this is the last
// workspace using it in single-machine mode.
func deleteSingleMachine(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	opts DeleteOptions,
) (bool, error) {
	singleMachineName := SingleMachineName(opts.DevsyConfig, client.Provider())
	if !opts.DevsyConfig.Current().IsSingleMachine(client.Provider()) ||
		client.WorkspaceConfig().Machine.ID != singleMachineName {
		return false, nil
	}

	otherExists, err := hasOtherWorkspaces(ctx, client, singleMachineName, opts)
	if err != nil {
		return false, fmt.Errorf("list workspaces: %w", err)
	}
	if otherExists {
		return false, nil
	}

	machineClient, err := GetMachine(opts.DevsyConfig, []string{singleMachineName})
	if err != nil {
		return false, fmt.Errorf("get machine: %w", err)
	}

	if err := machineClient.Delete(ctx, opts.ClientDelete); err != nil {
		return false, fmt.Errorf("delete machine: %w", err)
	}

	wsCfg := client.WorkspaceConfig()
	err = clientimplementation.DeleteWorkspaceFolder(
		clientimplementation.DeleteWorkspaceFolderParams{
			Context:              client.Context(),
			WorkspaceID:          client.Workspace(),
			SSHConfigPath:        wsCfg.SSHConfigPath,
			SSHConfigIncludePath: wsCfg.SSHConfigIncludePath,
		},
	)
	if err != nil {
		return false, err
	}

	log.Infof("deleted workspace %s", client.Workspace())

	return true, nil
}

// hasOtherWorkspaces reports whether any other workspace shares the same
// single-machine.
func hasOtherWorkspaces(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	machineName string,
	opts DeleteOptions,
) (bool, error) {
	workspaces, err := List(ctx, opts.DevsyConfig, false, opts.Owner)
	if err != nil {
		return false, err
	}

	for _, ws := range workspaces {
		if ws.ID != client.Workspace() && ws.Machine.ID == machineName {
			return true, nil
		}
	}

	return false, nil
}

func SweepOrphanWorkspaceDirs(contextName string) {
	workspaceDir, err := providerpkg.GetWorkspacesDir(contextName)
	if err != nil {
		log.Debugf("sweep orphan workspaces: get dir: %v", err)
		return
	}

	entries, err := os.ReadDir(workspaceDir)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Debugf("sweep orphan workspaces: read dir: %v", err)
		}
		return
	}

	for _, entry := range entries {
		removeIfOrphan(workspaceDir, entry)
	}
}

func removeIfOrphan(workspaceDir string, entry os.DirEntry) {
	if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
		return
	}

	configPath := filepath.Join(workspaceDir, entry.Name(), providerpkg.WorkspaceConfigFile)
	if _, err := os.Stat(configPath); err == nil || !os.IsNotExist(err) {
		return
	}

	if err := os.RemoveAll(filepath.Join(workspaceDir, entry.Name())); err != nil {
		log.Warnf("remove orphan workspace dir %s: %v", entry.Name(), err)
		return
	}
	log.Debugf("removed orphan workspace dir without config: workspace=%s", entry.Name())
}

// SweepOrphanContentDirs removes entries under the context's content dir
// (.../contexts/<ctx>/contents/) that have no corresponding workspace
// directory at all. Unlike SweepOrphanWorkspaceDirs (which checks for a
// missing workspace.json inside an existing workspace dir), an orphaned
// content dir means the workspace dir itself is already gone; left behind
// by a crash mid-delete or a killed process partway through
// DeleteWorkspaceFolder.
func SweepOrphanContentDirs(contextName string) {
	contentsDir, err := providerpkg.GetWorkspaceContentsDir(contextName)
	if err != nil {
		log.Debugf("sweep orphan content dirs: get contents dir: %v", err)
		return
	}

	entries, err := os.ReadDir(contentsDir)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Debugf("sweep orphan content dirs: read dir: %v", err)
		}
		return
	}

	for _, entry := range entries {
		removeIfContentOrphan(contextName, contentsDir, entry)
	}
}

func removeIfContentOrphan(contextName, contentsDir string, entry os.DirEntry) {
	if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
		return
	}

	workspaceDir, err := providerpkg.GetWorkspaceDir(contextName, entry.Name())
	if err != nil {
		return
	}
	if _, err := os.Stat(workspaceDir); err == nil || !os.IsNotExist(err) {
		return
	}

	if err := os.RemoveAll(filepath.Join(contentsDir, entry.Name())); err != nil {
		log.Warnf("remove orphan content dir %s: %v", entry.Name(), err)
		return
	}
	log.Debugf("removed orphan content dir with no matching workspace: workspace=%s", entry.Name())
}

func (opts DeleteOptions) quiesce(ctx context.Context, workspaceID string) error {
	quiescer := opts.quiescer
	if quiescer == nil {
		quiescer = StoreUpTaskQuiescer{}
	}
	if err := quiescer.Quiesce(ctx, workspaceID); err != nil {
		return fmt.Errorf(
			"cancel detached up tasks for workspace %s: %w",
			workspaceID,
			err,
		)
	}
	return nil
}

// isImportedLocalDelete reports whether the delete only unlinks an imported
// local workspace, which a force delete never does.
func isImportedLocalDelete(opts DeleteOptions, client client2.BaseWorkspaceClient) bool {
	return !opts.Force && client.WorkspaceConfig().Imported
}
