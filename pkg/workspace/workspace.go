package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/desktop"
	"github.com/devsy-org/devsy/internal/file"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/git"
	"github.com/devsy-org/devsy/internal/ide/ideparse"
	"github.com/devsy-org/devsy/internal/image"
	"github.com/devsy-org/devsy/internal/platform"
	"github.com/devsy-org/devsy/internal/terminal"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/encoding"
	"github.com/devsy-org/devsy/pkg/log"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
	"github.com/gofrs/flock"
)

const maxWorkspaceIDLength = 48

var errProvideWorkspaceArg = errors.New(
	"provide a workspace source: a folder, git repository or image",
)

// ErrWorkspaceNotFound maps to the Retryable exit code, which the backhaul SSH
// command retries on.
var ErrWorkspaceNotFound = clierr.ErrWorkspaceNotFound

// RemoteCreator is implemented by clients (ProxyClient, DaemonClient) that
// create workspaces on a remote platform.
type RemoteCreator interface {
	Create(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) error
}

// ResolveParams carries the `devsy up|build` CLI input used to find or create a workspace.
type ResolveParams struct {
	IDE                  string
	IDEOptions           []string
	Args                 []string
	DesiredID            string
	CreateOnly           bool
	DesiredMachine       string
	ProviderUserOptions  []string
	ReconfigureProvider  bool
	DevContainerImage    string
	DevContainerFeatures string
	Desktop              bool
	DevContainerPath     string
	DevContainerID       string
	DevContainerSource   string
	SSHConfigPath        string
	SSHConfigIncludePath string
	Source               *providerpkg.WorkspaceSource
	UID                  string
	ChangeLastUsed       bool
	Owner                platform.OwnerFilter
	MachineProfile       string
	Expiry               *ExpiryRequest
	Worktree             *providerpkg.WorkspaceWorktree
	Isolation            string
	AllowImages          []string
	ProviderNamed        bool
}

// Resolve finds an existing workspace matching the params or creates a new one,
// returning a ready-to-use client.
func Resolve(
	ctx context.Context,
	devsyConfig *config.Config,
	params ResolveParams,
) (client.BaseWorkspaceClient, error) {
	if err := ValidateID(params.DesiredID); err != nil {
		return nil, err
	}

	if params.Expiry != nil {
		if err := params.Expiry.Validate(); err != nil {
			return nil, err
		}
	}

	resolved, err := resolveWorkspace(ctx, devsyConfig, params)
	if err != nil {
		return nil, err
	}

	workspace, err := ideparse.RefreshIDEOptions(
		devsyConfig,
		resolved.workspace,
		params.IDE,
		params.IDEOptions,
	)
	if err != nil {
		return nil, err
	}

	if err := applyDevContainerOverrides(workspace, params); err != nil {
		return nil, err
	}

	if err := keepIsolation(devsyConfig, resolved, workspace, params.Isolation); err != nil {
		return nil, err
	}

	if err := keepAllowedImages(resolved.provider, workspace, params.AllowImages); err != nil {
		return nil, err
	}

	workspaceClient, err := getWorkspaceClient(
		devsyConfig,
		resolved.provider,
		workspace,
		resolved.machine,
	)
	if err != nil {
		return nil, err
	}

	userOptions := params.ProviderUserOptions
	switch {
	case resolved.created:
		userOptions = resolved.userOptions
	case params.MachineProfile != "":
		log.Warnf(
			"workspace %s already exists, so machine profile %q was not applied",
			workspace.ID, params.MachineProfile,
		)
	}

	if err := workspaceClient.RefreshOptions(
		ctx,
		userOptions,
		params.ReconfigureProvider,
	); err != nil {
		return nil, err
	}

	if err := saveExpiry(ctx, workspaceClient, resolved.provider, params.Expiry); err != nil {
		return nil, err
	}

	return workspaceClient, nil
}

// ValidateID checks an explicit workspace ID; empty leaves ID derivation to the source.
func ValidateID(desiredID string) error {
	if desiredID == "" {
		return nil
	}
	if providerpkg.ProviderNameRegEx.MatchString(desiredID) {
		return errors.New("workspace name may only contain lowercase letters, numbers or dashes")
	}
	if len(desiredID) > maxWorkspaceIDLength {
		return fmt.Errorf("workspace name cannot exceed %d characters", maxWorkspaceIDLength)
	}
	return nil
}

func applyDevContainerOverrides(workspace *providerpkg.Workspace, params ResolveParams) error {
	changed := applyDevContainerFields(workspace, params)
	desktopAdded, err := applyDesktop(workspace, params)
	if err != nil {
		return err
	}
	changed = changed || desktopAdded

	if !changed && workspace.Source.Container == "" {
		return nil
	}

	if err := providerpkg.SaveWorkspaceConfig(workspace); err != nil {
		return fmt.Errorf("save workspace: %w", err)
	}

	return nil
}

func applyDevContainerFields(workspace *providerpkg.Workspace, params ResolveParams) bool {
	changed := applyDevContainerSelection(workspace, params)
	if params.DevContainerImage != "" && workspace.DevContainerImage != params.DevContainerImage {
		workspace.DevContainerImage = params.DevContainerImage
		changed = true
	}
	if params.DevContainerFeatures != "" &&
		workspace.DevContainerFeatures != params.DevContainerFeatures {
		workspace.DevContainerFeatures = params.DevContainerFeatures
		changed = true
	}
	if params.Worktree != nil &&
		(workspace.Worktree == nil || workspace.Worktree.Branch != params.Worktree.Branch) {
		workspace.Worktree = params.Worktree
		changed = true
	}
	return changed
}

func sameFolder(a, b string) bool {
	first, firstErr := os.Stat(a)
	second, secondErr := os.Stat(b)
	return a == b || firstErr == nil && secondErr == nil && os.SameFile(first, second)
}

func applyDesktop(workspace *providerpkg.Workspace, params ResolveParams) (bool, error) {
	if !params.Desktop {
		return false, nil
	}
	features, err := desktop.WithFeature(workspace.DevContainerFeatures)
	if err != nil {
		return false, err
	}
	changed := features != workspace.DevContainerFeatures
	workspace.DevContainerFeatures = features
	return changed, nil
}

func applyDevContainerSelection(workspace *providerpkg.Workspace, params ResolveParams) bool {
	switch {
	case params.DevContainerSource != "":
		return setDevContainerSelection(workspace, params.DevContainerSource, "", "")
	case params.DevContainerPath != "":
		return setDevContainerSelection(workspace, "", params.DevContainerPath, "")
	case params.DevContainerID != "":
		return setDevContainerSelection(workspace, "", "", params.DevContainerID)
	default:
		return false
	}
}

func setDevContainerSelection(
	workspace *providerpkg.Workspace,
	source, path, id string,
) bool {
	changed := workspace.DevContainerSource != source ||
		workspace.DevContainerPath != path ||
		workspace.DevContainerID != id
	workspace.DevContainerSource = source
	workspace.DevContainerPath = path
	workspace.DevContainerID = id
	return changed
}

func getWorkspaceClient(
	devsyConfig *config.Config,
	provider *providerpkg.ProviderConfig,
	workspace *providerpkg.Workspace,
	machine *providerpkg.Machine,
) (client.BaseWorkspaceClient, error) {
	switch {
	case provider.IsProxyProvider():
		return clientimplementation.NewProxyClient(devsyConfig, provider, workspace)
	case provider.IsDaemonProvider():
		return nil, fmt.Errorf(
			"provider %q is a daemon provider, which is no longer supported",
			provider.Name,
		)
	default:
		return clientimplementation.NewWorkspaceClient(devsyConfig, provider, workspace, machine)
	}
}

// GetOptions holds the parameters for retrieving an existing workspace.
type GetOptions struct {
	DevsyConfig    *config.Config
	Args           []string
	ChangeLastUsed bool
	Owner          platform.OwnerFilter
	LocalOnly      bool
}

// Get retrieves an existing workspace, prompting for a selection when no args
// are given.
func Get(ctx context.Context, opts GetOptions) (client.BaseWorkspaceClient, error) {
	if len(opts.Args) == 0 {
		resolved, err := selectWorkspace(
			ctx,
			opts.DevsyConfig,
			selectWorkspaceParams{
				changeLastUsed: opts.ChangeLastUsed,
				owner:          opts.Owner,
				localOnly:      opts.LocalOnly,
			},
		)
		if err != nil {
			return nil, err
		}

		return getWorkspaceClient(
			opts.DevsyConfig,
			resolved.provider,
			resolved.workspace,
			resolved.machine,
		)
	}

	workspace, err := findWorkspaceByArgs(ctx, opts)
	if err != nil {
		return nil, err
	}
	if workspace == nil {
		return nil, fmt.Errorf("%w for args: %v", ErrWorkspaceNotFound, opts.Args)
	}

	return openExisting(opts.DevsyConfig, workspace.ID, opts.ChangeLastUsed)
}

func OpenLocal(devsyConfig *config.Config, id string) (client.BaseWorkspaceClient, error) {
	return openExisting(devsyConfig, id, false)
}

func openExisting(
	devsyConfig *config.Config,
	id string,
	changeLastUsed bool,
) (client.BaseWorkspaceClient, error) {
	resolved, err := loadExistingWorkspace(devsyConfig, id, changeLastUsed)
	if err != nil {
		return nil, err
	}

	return getWorkspaceClient(
		devsyConfig,
		resolved.provider,
		resolved.workspace,
		resolved.machine,
	)
}

func findWorkspaceByArgs(ctx context.Context, opts GetOptions) (*providerpkg.Workspace, error) {
	if opts.LocalOnly {
		return findLocalWorkspace(opts.DevsyConfig, opts.Args, ""), nil
	}
	return findWorkspace(ctx, opts.DevsyConfig, LookupOptions{Args: opts.Args, Owner: opts.Owner})
}

// Exists returns the ID of a matching workspace, or an empty string if none
// exists.
// LookupOptions selects a workspace by its arguments, an explicit ID or the owner filter.
type LookupOptions struct {
	Args  []string
	ID    string
	Owner platform.OwnerFilter
}

func Exists(ctx context.Context, devsyConfig *config.Config, opts LookupOptions) string {
	workspace, _ := findWorkspace(ctx, devsyConfig, opts)
	if workspace == nil {
		return ""
	}

	return workspace.ID
}

// resolveWorkspace finds an existing workspace matching the params or creates a
// new one, removing the freshly-created folder if creation fails.
func resolveWorkspace(
	ctx context.Context,
	devsyConfig *config.Config,
	params ResolveParams,
) (resolvedWorkspace, error) {
	if params.CreateOnly && (params.DesiredID == "" || len(params.Args) == 0) {
		return resolvedWorkspace{}, errors.New(
			"creating a new workspace requires an explicit ID and source",
		)
	}
	if err := resolveWorkspaceSSHPaths(&params); err != nil {
		return resolvedWorkspace{}, err
	}
	if len(params.Args) == 0 {
		return resolveWorkspaceWithoutArgs(ctx, devsyConfig, params)
	}

	isLocalPath, name := file.IsLocalDir(params.Args[0])
	workspaceID := cmp.Or(params.DesiredID, ToID(name))

	unlock, err := lockWorkspaceCreation(ctx, devsyConfig.DefaultContext, workspaceID)
	if err != nil {
		return resolvedWorkspace{}, err
	}
	defer unlock()

	lookup := LookupOptions{ID: workspaceID, Owner: params.Owner}
	if params.CreateOnly {
		if err := requireUnusedID(ctx, devsyConfig, lookup); err != nil {
			return resolvedWorkspace{}, err
		}
	} else if Exists(ctx, devsyConfig, lookup) != "" {
		return reuseWorkspace(devsyConfig, workspaceID, params)
	}

	return resolveNewWorkspace(ctx, devsyConfig, createWorkspaceParams{
		workspaceID:          workspaceID,
		name:                 name,
		desiredMachine:       params.DesiredMachine,
		providerUserOptions:  params.ProviderUserOptions,
		sshConfigPath:        params.SSHConfigPath,
		sshConfigIncludePath: params.SSHConfigIncludePath,
		source:               params.Source,
		isLocalPath:          isLocalPath,
		uid:                  params.UID,
		machineProfile:       params.MachineProfile,
		expiry:               params.Expiry,
		isolation:            params.Isolation,
		providerNamed:        params.ProviderNamed,
	}, params.Args[0])
}

func resolveNewWorkspace(
	ctx context.Context,
	devsyConfig *config.Config,
	params createWorkspaceParams,
	sourceArg string,
) (resolvedWorkspace, error) {
	workspaceID := params.workspaceID
	if hasWorkspaceRecord(devsyConfig.DefaultContext, workspaceID) {
		return resolvedWorkspace{}, fmt.Errorf(
			"workspace %s exists but could not be loaded, so it was left untouched. "+
				"Run 'devsy workspace delete %s --force' to remove it",
			workspaceID, workspaceID,
		)
	}

	if params.source == nil && !params.isLocalPath && looksLikeLocalPath(sourceArg) {
		return resolvedWorkspace{}, localFolderError(sourceArg)
	}

	resolved, err := createWorkspace(ctx, devsyConfig, params)
	if err != nil {
		_ = clientimplementation.DeleteWorkspaceFolder(
			clientimplementation.DeleteWorkspaceFolderParams{
				Context:              devsyConfig.DefaultContext,
				WorkspaceID:          workspaceID,
				SSHConfigPath:        params.sshConfigPath,
				SSHConfigIncludePath: params.sshConfigIncludePath,
			},
		)
		return resolvedWorkspace{}, err
	}

	return resolved, nil
}

func resolveWorkspaceSSHPaths(params *ResolveParams) error {
	if params.SSHConfigPath == "" && params.SSHConfigIncludePath == "" {
		return nil
	}

	paths, err := resolveSSHPaths(params.SSHConfigPath, params.SSHConfigIncludePath)
	if err != nil {
		return fmt.Errorf("resolve workspace ssh config paths: %w", err)
	}
	if params.SSHConfigPath != "" {
		params.SSHConfigPath = paths.config
	}
	params.SSHConfigIncludePath = paths.include
	return nil
}

func reuseWorkspace(
	devsyConfig *config.Config,
	workspaceID string,
	params ResolveParams,
) (resolvedWorkspace, error) {
	if err := checkReusable(devsyConfig.DefaultContext, workspaceID, params); err != nil {
		return resolvedWorkspace{}, err
	}
	return loadExistingWorkspace(devsyConfig, workspaceID, params.ChangeLastUsed)
}

func checkReusable(contextName, workspaceID string, params ResolveParams) error {
	snapshot := ""
	if params.Source != nil {
		snapshot = params.Source.Snapshot
	}
	if snapshot == "" && params.Worktree == nil {
		return nil
	}
	current, err := providerpkg.LoadWorkspaceConfig(contextName, workspaceID)
	if err != nil {
		return err
	}
	if snapshot != "" && current.Source.Snapshot != snapshot {
		return fmt.Errorf(
			"workspace %s already exists and was not created from this snapshot, "+
				"so it was left untouched. Restore into a new workspace ID instead",
			workspaceID,
		)
	}
	return checkBranchFolder(current, params.Worktree)
}

func checkBranchFolder(
	current *providerpkg.Workspace,
	worktree *providerpkg.WorkspaceWorktree,
) error {
	if worktree == nil || sameFolder(current.Source.LocalFolder, worktree.Path) {
		return nil
	}
	return fmt.Errorf("workspace %s already exists for something else; choose a name with %s",
		current.ID, names.Flag(names.ID))
}

func lockWorkspaceCreation(ctx context.Context, contextName, workspaceID string) (func(), error) {
	path, err := clientimplementation.WorkspaceLockPath(contextName, workspaceID)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("create workspace locks dir: %w", err)
	}
	lock := flock.New(path + ".create")
	locked, err := lock.TryLock()
	if err == nil && !locked {
		log.Infof("waiting for another command that is creating workspace %s", workspaceID)
		_, err = lock.TryLockContext(ctx, time.Second)
	}
	if err != nil {
		return nil, fmt.Errorf("lock workspace creation: %w", err)
	}
	return func() { _ = lock.Unlock() }, nil
}

func localFolderError(source string) error {
	if _, err := os.Stat(source); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read local folder %q: %w", source, err)
	}

	return fmt.Errorf("local folder %q does not exist", source)
}

func looksLikeLocalPath(source string) bool {
	if filepath.IsAbs(source) || source == "." || source == ".." {
		return true
	}
	for _, prefix := range []string{"./", "../", "~/", `.\`, `..\`, `~\`, `\`} {
		if strings.HasPrefix(source, prefix) {
			return true
		}
	}
	return false
}

type resolvedWorkspace struct {
	provider  *providerpkg.ProviderConfig
	workspace *providerpkg.Workspace
	machine   *providerpkg.Machine

	created     bool
	userOptions []string
}

func resolveWorkspaceWithoutArgs(
	ctx context.Context,
	devsyConfig *config.Config,
	params ResolveParams,
) (resolvedWorkspace, error) {
	if params.DesiredID != "" {
		workspace, err := findWorkspace(
			ctx,
			devsyConfig,
			LookupOptions{ID: params.DesiredID, Owner: params.Owner},
		)
		if err != nil {
			return resolvedWorkspace{}, fmt.Errorf("find workspace: %w", err)
		}
		if workspace == nil {
			return resolvedWorkspace{}, fmt.Errorf("workspace %s doesn't exist", params.DesiredID)
		}
		return loadExistingWorkspace(devsyConfig, workspace.ID, params.ChangeLastUsed)
	}

	return selectWorkspace(ctx, devsyConfig, selectWorkspaceParams{
		changeLastUsed:       params.ChangeLastUsed,
		sshConfigPath:        params.SSHConfigPath,
		sshConfigIncludePath: params.SSHConfigIncludePath,
		owner:                params.Owner,
	})
}

type createWorkspaceParams struct {
	workspaceID          string
	name                 string
	desiredMachine       string
	providerUserOptions  []string
	sshConfigPath        string
	sshConfigIncludePath string
	source               *providerpkg.WorkspaceSource
	isLocalPath          bool
	uid                  string
	machineProfile       string
	expiry               *ExpiryRequest
	isolation            string
	providerNamed        bool
}

// createWorkspace builds a new workspace config and provisions any backing
// machine or remote instance the provider requires.
func createWorkspace(
	ctx context.Context,
	devsyConfig *config.Config,
	params createWorkspaceParams,
) (resolvedWorkspace, error) {
	provider, err := providerForNewWorkspace(devsyConfig, params)
	if err != nil {
		return resolvedWorkspace{}, err
	}
	if err := checkNewWorkspaceRequest(provider.Config, params); err != nil {
		return resolvedWorkspace{}, err
	}

	workspace := resolveWorkspaceConfig(ctx, provider, devsyConfig, resolveWorkspaceConfigParams{
		name:                 params.name,
		workspaceID:          params.workspaceID,
		source:               params.source,
		isLocalPath:          params.isLocalPath,
		sshConfigPath:        params.sshConfigPath,
		sshConfigIncludePath: params.sshConfigIncludePath,
		uid:                  params.uid,
	})
	workspace.Isolation = params.isolation

	if err := assignDesiredMachine(provider, workspace, params.desiredMachine); err != nil {
		return resolvedWorkspace{}, err
	}

	userOptions, err := profileOptions(devsyConfig, provider, workspace, params)
	if err != nil {
		return resolvedWorkspace{}, err
	}

	workspace, machineConfig, err := provisionWorkspaceBacking(ctx, machineProvisionParams{
		devsyConfig:         devsyConfig,
		provider:            provider,
		workspace:           workspace,
		providerUserOptions: userOptions,
	})
	if err != nil {
		return resolvedWorkspace{}, err
	}

	return resolvedWorkspace{
		provider:  provider.Config,
		workspace: workspace,
		machine:   machineConfig,

		created:     true,
		userOptions: userOptions,
	}, nil
}

var (
	errPlatformExpiry  = errors.New("expiry is not supported for platform workspaces")
	errPlatformProfile = errors.New("machine profiles are not supported for platform workspaces")
)

func checkNewWorkspaceRequest(
	provider *providerpkg.ProviderConfig,
	params createWorkspaceParams,
) error {
	platform := provider.IsProxyProvider() || provider.IsDaemonProvider()
	if platform && params.machineProfile != "" {
		return errPlatformProfile
	}
	if params.expiry == nil {
		return nil
	}
	if params.expiry.After > 0 && provider.IsProxyProvider() {
		return errPlatformExpiry
	}
	if params.expiry.actionWithoutTime() {
		return errExpiryNeedsTime
	}
	return nil
}

func profileOptions(
	devsyConfig *config.Config,
	provider *ProviderWithOptions,
	workspace *providerpkg.Workspace,
	params createWorkspaceParams,
) ([]string, error) {
	if params.machineProfile == "" {
		return params.providerUserOptions, nil
	}
	if provider.Config.IsMachineProvider() {
		server := workspace.Machine.ID
		if server == "" && provider.State != nil && provider.State.SingleMachine {
			server = SingleMachineName(devsyConfig, provider.Config.Name)
		}
		if server != "" && providerpkg.MachineExists(devsyConfig.DefaultContext, server) {
			return nil, fmt.Errorf(
				"server %s already exists, so machine profile %q cannot change its size",
				server, params.machineProfile,
			)
		}
	}
	return providerpkg.ApplyMachineProfile(
		devsyConfig.DefaultContext,
		provider.Config,
		params.machineProfile,
		params.providerUserOptions,
	)
}

type expirySetter interface {
	SetExpiry(expiresAt *types.Time, onExpiry string)
}

func saveExpiry(
	ctx context.Context,
	workspaceClient client.BaseWorkspaceClient,
	provider *providerpkg.ProviderConfig,
	request *ExpiryRequest,
) error {
	if request == nil {
		return nil
	}
	if request.After > 0 && provider.IsProxyProvider() {
		return errPlatformExpiry
	}
	workspace := workspaceClient.WorkspaceConfig()
	if !request.changes(workspace, time.Now()) {
		return nil
	}
	saved, err := writeExpiry(ctx, workspace, *request)
	if err != nil {
		return err
	}
	if setter, ok := workspaceClient.(expirySetter); ok {
		setter.SetExpiry(saved.ExpiresAt, saved.OnExpiry)
	}
	return nil
}

func SetExpiry(ctx context.Context, workspace *providerpkg.Workspace, request ExpiryRequest) error {
	if err := request.Validate(); err != nil {
		return err
	}
	_, err := writeExpiry(ctx, workspace, request)
	return err
}

func writeExpiry(
	ctx context.Context,
	workspace *providerpkg.Workspace,
	request ExpiryRequest,
) (*providerpkg.Workspace, error) {
	unlock, err := lockWorkspaceLifecycle(ctx, workspace)
	if err != nil {
		return nil, err
	}
	defer unlock()
	unlockExpiry, err := lockExpiry(ctx, workspace.Context, workspace.ID)
	if err != nil {
		return nil, err
	}
	defer unlockExpiry()

	current, err := providerpkg.LoadWorkspaceConfig(workspace.Context, workspace.ID)
	if err != nil {
		return nil, fmt.Errorf("load workspace to change its expiry: %w", err)
	}
	if current.UID != workspace.UID {
		return nil, fmt.Errorf("workspace %s was replaced", workspace.ID)
	}
	changed, err := applyExpiry(current, request, time.Now())
	if err != nil {
		return nil, err
	}
	if changed {
		if err := providerpkg.SaveWorkspaceConfig(current); err != nil {
			return nil, fmt.Errorf("save workspace expiry: %w", err)
		}
	}
	return current, nil
}

func lockWorkspaceLifecycle(
	ctx context.Context,
	workspace *providerpkg.Workspace,
) (func(), error) {
	path, err := clientimplementation.WorkspaceLockPath(workspace.Context, workspace.ID)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("create workspace locks dir: %w", err)
	}
	lock := flock.New(path)
	if _, err := lock.TryLockContext(ctx, time.Second); err != nil {
		return nil, fmt.Errorf("lock workspace to change its expiry: %w", err)
	}
	unlock := func() { _ = lock.Unlock() }
	if !providerpkg.WorkspaceExists(workspace.Context, workspace.ID) {
		unlock()
		return nil, fmt.Errorf("workspace %s was deleted", workspace.ID)
	}
	return unlock, nil
}

func provisionWorkspaceBacking(
	ctx context.Context,
	p machineProvisionParams,
) (*providerpkg.Workspace, *providerpkg.Machine, error) {
	switch {
	case p.provider.Config.IsMachineProvider() && p.workspace.Machine.ID == "":
		machineConfig, err := provisionManagedMachine(ctx, p)
		return p.workspace, machineConfig, err
	case p.provider.Config.IsProxyProvider() || p.provider.Config.IsDaemonProvider():
		updated, err := resolvePlatformWorkspace(ctx, p.devsyConfig, p.provider, p.workspace)
		return updated, nil, err
	default:
		machineConfig, err := saveAndLoadExistingMachine(p.provider, p.workspace)
		return p.workspace, machineConfig, err
	}
}

func loadInitializedProvider(devsyConfig *config.Config) (*ProviderWithOptions, error) {
	provider, _, err := LoadProviders(devsyConfig)
	if err != nil {
		return nil, err
	}
	if provider.State == nil || !provider.State.Initialized {
		return nil, fmt.Errorf(
			"provider %q is not initialized, run 'devsy provider init %s' first",
			provider.Config.Name,
			provider.Config.Name,
		)
	}
	return provider, nil
}

func assignDesiredMachine(
	provider *ProviderWithOptions,
	workspace *providerpkg.Workspace,
	desiredMachine string,
) error {
	if desiredMachine == "" {
		return nil
	}
	if !provider.Config.IsMachineProvider() {
		return fmt.Errorf("provider %s cannot create servers", provider.Config.Name)
	}
	if !providerpkg.MachineExists(workspace.Context, desiredMachine) {
		return fmt.Errorf("server %s doesn't exist", desiredMachine)
	}

	workspace.Machine = providerpkg.WorkspaceMachineConfig{ID: desiredMachine}
	return nil
}

type machineProvisionParams struct {
	devsyConfig         *config.Config
	provider            *ProviderWithOptions
	workspace           *providerpkg.Workspace
	providerUserOptions []string
}

func provisionManagedMachine(
	ctx context.Context,
	params machineProvisionParams,
) (*providerpkg.Machine, error) {
	workspace := params.workspace
	if params.provider.State != nil && params.provider.State.SingleMachine {
		workspace.Machine.ID = SingleMachineName(params.devsyConfig, params.provider.Config.Name)
	} else {
		workspace.Machine.ID = encoding.CreateNewUIDShort(workspace.ID)
		workspace.Machine.AutoDelete = true
	}

	if err := providerpkg.SaveWorkspaceConfig(workspace); err != nil {
		return nil, fmt.Errorf("save config: %w", err)
	}

	if providerpkg.MachineExists(params.devsyConfig.DefaultContext, workspace.Machine.ID) {
		log.Infof("reuse existing machine %q for workspace %q", workspace.Machine.ID, workspace.ID)
		machineConfig, err := providerpkg.LoadMachineConfig(workspace.Context, workspace.Machine.ID)
		if err != nil {
			return nil, fmt.Errorf("load machine config: %w", err)
		}
		return machineConfig, nil
	}

	return createManagedMachine(ctx, params)
}

// createManagedMachine creates the machine folder and drives the machine client
// through option refresh and creation, removing the folder on failure.
func createManagedMachine(
	ctx context.Context,
	params machineProvisionParams,
) (*providerpkg.Machine, error) {
	workspace := params.workspace
	machineConfig, err := createMachine(
		workspace.Context,
		workspace.Machine.ID,
		params.provider.Config.Name,
	)
	if err != nil {
		return nil, err
	}

	machineClient, err := clientimplementation.NewMachineClient(
		params.devsyConfig,
		params.provider.Config,
		machineConfig,
	)
	if err != nil {
		return nil, cleanupMachineFolder(machineConfig, err)
	}

	if err := machineClient.RefreshOptions(ctx, params.providerUserOptions, false); err != nil {
		return nil, cleanupMachineFolder(machineConfig, err)
	}

	if err := machineClient.Create(ctx); err != nil {
		return nil, cleanupMachineFolder(machineConfig, err)
	}

	return machineConfig, nil
}

// cleanupMachineFolder removes a machine folder and returns the original cause.
func cleanupMachineFolder(machineConfig *providerpkg.Machine, cause error) error {
	_ = clientimplementation.DeleteMachineFolder(machineConfig.Context, machineConfig.ID)
	return cause
}

// resolvePlatformWorkspace saves the workspace, hands provisioning to the remote platform
// process, and reloads the config it wrote back. The platform process renders its
// form over os i/o and cannot call back into this process, so state is exchanged
// through the workspace config file.
func resolvePlatformWorkspace(
	ctx context.Context,
	devsyConfig *config.Config,
	provider *ProviderWithOptions,
	workspace *providerpkg.Workspace,
) (*providerpkg.Workspace, error) {
	if err := providerpkg.SaveWorkspaceConfig(workspace); err != nil {
		return nil, fmt.Errorf("save config: %w", err)
	}

	err := resolvePlatformInstance(platformInstanceParams{
		ctx:          ctx,
		devsyConfig:  devsyConfig,
		providerName: provider.Config.Name,
		workspace:    workspace,
		stdin:        os.Stdin,
		stdout:       os.Stdout,
		stderr:       os.Stderr,
	})
	if err != nil {
		return nil, err
	}

	reloaded, err := providerpkg.LoadWorkspaceConfig(workspace.Context, workspace.ID)
	if err != nil {
		return nil, err
	}

	return reloaded, nil
}

func saveAndLoadExistingMachine(
	provider *ProviderWithOptions,
	workspace *providerpkg.Workspace,
) (*providerpkg.Machine, error) {
	if err := providerpkg.SaveWorkspaceConfig(workspace); err != nil {
		return nil, fmt.Errorf("save config: %w", err)
	}

	if provider.Config.IsMachineProvider() && workspace.Machine.ID != "" {
		machineConfig, err := providerpkg.LoadMachineConfig(workspace.Context, workspace.Machine.ID)
		if err != nil {
			return nil, fmt.Errorf("load machine config: %w", err)
		}
		return machineConfig, nil
	}

	return nil, nil
}

type resolveWorkspaceConfigParams struct {
	name                 string
	workspaceID          string
	source               *providerpkg.WorkspaceSource
	isLocalPath          bool
	sshConfigPath        string
	sshConfigIncludePath string
	uid                  string
}

func resolveWorkspaceConfig(
	ctx context.Context,
	defaultProvider *ProviderWithOptions,
	devsyConfig *config.Config,
	params resolveWorkspaceConfigParams,
) *providerpkg.Workspace {
	now := types.Now()
	uid := params.uid
	if uid == "" {
		uid = encoding.CreateNewUID(devsyConfig.DefaultContext, params.workspaceID)
	}

	workspace := &providerpkg.Workspace{
		ID:      params.workspaceID,
		UID:     uid,
		Context: devsyConfig.DefaultContext,
		Provider: providerpkg.WorkspaceProviderConfig{
			Name: defaultProvider.Config.Name,
		},
		CreationTimestamp:    now,
		LastUsedTimestamp:    now,
		SSHConfigPath:        params.sshConfigPath,
		SSHConfigIncludePath: params.sshConfigIncludePath,
	}

	workspace.Source, workspace.Picture = resolveWorkspaceSource(ctx, params)

	return workspace
}

// resolveWorkspaceSource classifies the workspace source, probing git and image
// registries as needed. It returns the source and, for git repositories, a
// project picture.
func resolveWorkspaceSource(
	ctx context.Context,
	params resolveWorkspaceConfigParams,
) (providerpkg.WorkspaceSource, string) {
	if params.source != nil {
		return *params.source, ""
	}

	if params.isLocalPath {
		return providerpkg.WorkspaceSource{LocalFolder: params.name}, ""
	}

	info := git.NormalizeRepository(params.name)
	if strings.HasSuffix(params.name, ".git") ||
		git.PingRepository(info.Repository, git.GetDefaultExtraEnv(false)) {
		return gitWorkspaceSource(info, info.Repository), getProjectImage(params.name)
	}

	if _, err := image.GetImage(ctx, params.name); err == nil {
		return providerpkg.WorkspaceSource{Image: params.name}, ""
	}

	return gitWorkspaceSource(info, cmp.Or(info.Repository, params.name)), ""
}

// gitWorkspaceSource builds a git workspace source from parsed repository info,
// using repository for the GitRepository field.
func gitWorkspaceSource(info *git.GitInfo, repository string) providerpkg.WorkspaceSource {
	return providerpkg.WorkspaceSource{
		GitRepository:  repository,
		GitPRReference: info.PR,
		GitBranch:      info.Branch,
		GitCommit:      info.Commit,
		GitSubPath:     info.SubPath,
	}
}

// ensureWorkspaceID returns the workspace id, deriving it from the first arg
// when not explicitly provided, or an empty string when neither is available.
func ensureWorkspaceID(args []string, workspaceID string) string {
	if len(args) == 0 && workspaceID == "" {
		return ""
	}

	if workspaceID == "" {
		_, name := file.IsLocalDir(args[0])
		workspaceID = ToID(name)
	}

	return workspaceID
}

func ResolveID(arg string) string {
	return ensureWorkspaceID([]string{arg}, "")
}

func findLocalWorkspace(
	devsyConfig *config.Config,
	args []string,
	workspaceID string,
) *providerpkg.Workspace {
	workspaceID = ensureWorkspaceID(args, workspaceID)
	if workspaceID == "" {
		return nil
	}

	allWorkspaces, err := ListLocalWorkspaces(devsyConfig.DefaultContext, false)
	if err != nil {
		log.Debugf("list workspaces: %v", err)
		return nil
	}

	for _, workspace := range allWorkspaces {
		if workspace.ID == workspaceID {
			return workspace
		}
	}

	return nil
}

// findWorkspace looks up a workspace among all known ones, marking a matching
// platform workspace as imported and persisting it locally.
func findWorkspace(
	ctx context.Context,
	devsyConfig *config.Config,
	opts LookupOptions,
) (*providerpkg.Workspace, error) {
	workspaceID := ensureWorkspaceID(opts.Args, opts.ID)
	if workspaceID == "" {
		return nil, nil
	}

	allWorkspaces, err := List(ctx, devsyConfig, false, opts.Owner)
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}

	for _, workspace := range allWorkspaces {
		if workspace.ID != workspaceID {
			continue
		}

		if workspace.IsPlatform() {
			workspace.Imported = true
			if err := providerpkg.SaveWorkspaceConfig(workspace); err != nil {
				return nil, fmt.Errorf("save workspace config: %w", err)
			}
		}

		return workspace, nil
	}

	return nil, nil
}

type selectWorkspaceParams struct {
	changeLastUsed       bool
	sshConfigPath        string
	sshConfigIncludePath string
	owner                platform.OwnerFilter
	localOnly            bool
}

func selectWorkspace(
	ctx context.Context,
	devsyConfig *config.Config,
	params selectWorkspaceParams,
) (resolvedWorkspace, error) {
	if !terminal.IsTerminalIn {
		return resolvedWorkspace{}, errProvideWorkspaceArg
	}

	workspaces, err := listSelectableWorkspaces(ctx, devsyConfig, params)
	if err != nil {
		return resolvedWorkspace{}, err
	}
	if len(workspaces) == 0 {
		return resolvedWorkspace{}, errors.Join(ErrNoWorkspaceFound, errProvideWorkspaceArg)
	}

	selectedWorkspace, err := promptWorkspaceSelection(workspaces)
	if err != nil {
		return resolvedWorkspace{}, err
	}

	sel, err := selectPlatformWorkspace(
		devsyConfig, workspaces, selectedWorkspace, params,
	)
	if err != nil {
		return resolvedWorkspace{}, err
	}
	if sel.handled {
		return resolvedWorkspace{provider: sel.provider, workspace: sel.workspace}, nil
	}

	return loadExistingWorkspace(devsyConfig, selectedWorkspace.ID, params.changeLastUsed)
}

type platformWorkspaceSelection struct {
	provider  *providerpkg.ProviderConfig
	workspace *providerpkg.Workspace
	handled   bool
}

func selectPlatformWorkspace(
	devsyConfig *config.Config,
	workspaces []*providerpkg.Workspace,
	selectedWorkspace *providerpkg.Workspace,
	params selectWorkspaceParams,
) (platformWorkspaceSelection, error) {
	for _, workspace := range workspaces {
		if workspace.ID != selectedWorkspace.ID || !workspace.IsPlatform() {
			continue
		}
		providerConfig, err := importSelectedPlatformWorkspace(devsyConfig, workspace, params)
		if err != nil {
			return platformWorkspaceSelection{}, err
		}
		return platformWorkspaceSelection{
			provider:  providerConfig,
			workspace: workspace,
			handled:   true,
		}, nil
	}

	return platformWorkspaceSelection{}, nil
}

// listSelectableWorkspaces lists the candidate workspaces, most recently used
// first.
func listSelectableWorkspaces(
	ctx context.Context,
	devsyConfig *config.Config,
	params selectWorkspaceParams,
) ([]*providerpkg.Workspace, error) {
	var (
		workspaces []*providerpkg.Workspace
		err        error
	)
	if params.localOnly {
		workspaces, err = ListLocalWorkspaces(devsyConfig.DefaultContext, false)
	} else {
		workspaces, err = List(ctx, devsyConfig, false, params.owner)
	}
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}

	slices.SortStableFunc(workspaces, func(a, b *providerpkg.Workspace) int {
		return cmp.Compare(b.LastUsedTimestamp.Unix(), a.LastUsedTimestamp.Unix())
	})

	return workspaces, nil
}

func promptWorkspaceSelection(workspaces []*providerpkg.Workspace) (*providerpkg.Workspace, error) {
	options := make([]huh.Option[*providerpkg.Workspace], 0, len(workspaces))
	for _, workspace := range workspaces {
		key := workspace.ID
		if workspace.IsPlatform() && workspace.Platform.DisplayName != "" {
			key = fmt.Sprintf("%s (%s)", workspace.Platform.DisplayName, workspace.ID)
		}
		options = append(options, huh.NewOption(key, workspace))
	}

	var selectedWorkspace *providerpkg.Workspace
	form := huh.NewForm(
		huh.NewGroup(
			huh.NewSelect[*providerpkg.Workspace]().
				Title("Select a workspace from the list below").
				Options(options...).
				Value(&selectedWorkspace),
		),
	)
	if err := form.Run(); err != nil {
		return nil, err
	}
	if selectedWorkspace == nil {
		return nil, errors.New("no workspace selected")
	}

	return selectedWorkspace, nil
}

func importSelectedPlatformWorkspace(
	devsyConfig *config.Config,
	workspace *providerpkg.Workspace,
	params selectWorkspaceParams,
) (*providerpkg.ProviderConfig, error) {
	if workspace.SSHConfigPath == "" && params.sshConfigPath != "" {
		workspace.SSHConfigPath = params.sshConfigPath
	}
	if workspace.SSHConfigIncludePath == "" && params.sshConfigIncludePath != "" {
		workspace.SSHConfigIncludePath = params.sshConfigIncludePath
	}
	workspace.Imported = true
	if err := providerpkg.SaveWorkspaceConfig(workspace); err != nil {
		return nil, fmt.Errorf("save workspace config %q: %w", workspace.ID, err)
	}

	providerConfig, err := providerpkg.LoadProviderConfig(
		devsyConfig.DefaultContext,
		workspace.Provider.Name,
	)
	if err != nil {
		return nil, fmt.Errorf("load provider config %q: %w", workspace.Provider.Name, err)
	}

	return providerConfig, nil
}

func loadExistingWorkspace(
	devsyConfig *config.Config,
	workspaceID string,
	changeLastUsed bool,
) (resolvedWorkspace, error) {
	workspaceConfig, err := providerpkg.LoadWorkspaceConfig(devsyConfig.DefaultContext, workspaceID)
	if err != nil {
		return resolvedWorkspace{}, err
	}

	providerWithOptions, err := FindProvider(devsyConfig, workspaceConfig.Provider.Name)
	if err != nil {
		return resolvedWorkspace{}, err
	}

	if changeLastUsed {
		workspaceConfig.LastUsedTimestamp = types.Now()
		if err := providerpkg.SaveWorkspaceConfig(workspaceConfig); err != nil {
			return resolvedWorkspace{}, err
		}
	}

	var machineConfig *providerpkg.Machine
	if workspaceConfig.Machine.ID != "" {
		machineConfig, err = providerpkg.LoadMachineConfig(
			workspaceConfig.Context,
			workspaceConfig.Machine.ID,
		)
		if err != nil {
			return resolvedWorkspace{}, fmt.Errorf("load machine config: %w", err)
		}
	}

	return resolvedWorkspace{
		provider:  providerWithOptions.Config,
		workspace: workspaceConfig,
		machine:   machineConfig,
	}, nil
}

type platformInstanceParams struct {
	ctx          context.Context
	devsyConfig  *config.Config
	providerName string
	workspace    *providerpkg.Workspace
	stdin        io.Reader
	stdout       io.Writer
	stderr       io.Writer
}

func resolvePlatformInstance(params platformInstanceParams) error {
	foundProvider, err := FindProvider(params.devsyConfig, params.providerName)
	if err != nil {
		return err
	}

	workspaceClient, err := getWorkspaceClient(
		params.devsyConfig,
		foundProvider.Config,
		params.workspace,
		nil,
	)
	if err != nil {
		return err
	}

	if c, ok := workspaceClient.(RemoteCreator); ok {
		return c.Create(params.ctx, params.stdin, params.stdout, params.stderr)
	}

	return fmt.Errorf(
		"client %T for provider %q does not implement RemoteCreator",
		workspaceClient,
		params.providerName,
	)
}
