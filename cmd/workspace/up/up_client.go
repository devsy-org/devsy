package up

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/file"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/netlimit"
	options2 "github.com/devsy-org/devsy/internal/options"
	"github.com/devsy-org/devsy/internal/secrets"
	snapshotpkg "github.com/devsy-org/devsy/internal/snapshot"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/encoding"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
)

func mergeDevsyUpOptions(baseOptions *provider2.CLIOptions) error {
	merged := *baseOptions
	merged.WorkspaceEnv = nil
	merged.InitEnv = nil
	merged.PrebuildRepositories = nil
	merged.IDEOptions = nil
	found, err := clientimplementation.DecodeOptionsFromEnv(config.EnvFlagsUp, &merged)
	if err != nil {
		return fmt.Errorf("decode up options: %w", err)
	}
	if !found {
		return nil
	}

	merged.WorkspaceEnv = append(baseOptions.WorkspaceEnv, merged.WorkspaceEnv...)
	merged.InitEnv = append(baseOptions.InitEnv, merged.InitEnv...)
	merged.PrebuildRepositories = append(
		baseOptions.PrebuildRepositories,
		merged.PrebuildRepositories...)
	merged.IDEOptions = append(baseOptions.IDEOptions, merged.IDEOptions...)
	*baseOptions = merged
	return nil
}

func mergeEnvFromFiles(baseOptions *provider2.CLIOptions) error {
	var variables []string
	for _, file := range baseOptions.WorkspaceEnvFile {
		envFromFile, err := config2.ParseKeyValueFile(file)
		if err != nil {
			return err
		}
		variables = append(variables, envFromFile...)
	}
	baseOptions.WorkspaceEnv = append(baseOptions.WorkspaceEnv, variables...)

	return nil
}

func (cmd *UpCmd) prepareClient(
	ctx context.Context,
	devsyConfig *config.Config,
	args []string,
) (client2.BaseWorkspaceClient, error) {
	source, err := cmd.prepareSource(ctx, devsyConfig, args)
	if err != nil {
		return nil, err
	}

	if err := checkFeatures(cmd.AdditionalFeatures); err != nil {
		return nil, err
	}

	cmd.resolveSSHConfig(devsyConfig)
	args = cmd.ensureArgs(args)

	existed := cmd.checkWorkspaceExisted(ctx, devsyConfig, args)
	presentationID := cmd.targetWorkspaceID(args)
	if err := cmd.validateTarget(devsyConfig, presentationID, existed); err != nil {
		return nil, err
	}

	log.Debugf("resolving workspace with ide=%q launch=%q", cmd.IDE, cmd.IDELaunch)
	resolver := cmd.resolveWorkspace
	if resolver == nil {
		resolver = workspace2.Resolve
	}
	params := cmd.resolveParams(args, source, devsyConfig)
	if !existed && params.UID == "" {
		params.UID = encoding.CreateNewUID(devsyConfig.DefaultContext, presentationID)
	}
	client, err := resolver(ctx, devsyConfig, params)
	if err != nil {
		return nil, err
	}

	if err := cmd.validateInteractiveRoute(client); err != nil {
		return nil, err
	}
	// The early existence check can be stale: only a workspace this call created may be
	// removed on failure, so anything resolved with another UID counts as existing.
	existed = existed || !createdByUs(client, params.UID)
	if cmd.createOnly && existed {
		return nil, fmt.Errorf("workspace %q already exists; choose an unused ID", presentationID)
	}
	cmd.createdWorkspace = !existed
	cmd.restoreFeatures(client.WorkspaceConfig())
	if err := cmd.postResolveWorkspace(ctx, devsyConfig, client, existed); err != nil {
		return nil, err
	}
	return client, nil
}

func (cmd *UpCmd) prepareSource(
	ctx context.Context,
	devsyConfig *config.Config,
	args []string,
) (*provider2.WorkspaceSource, error) {
	if err := cmd.validateInteractiveRoute(nil); err != nil {
		return nil, err
	}
	if err := cmd.prepareClientEnvironment(devsyConfig, args, ctx); err != nil {
		return nil, err
	}

	source, err := cmd.parseWorkspaceSource()
	if err != nil {
		return nil, err
	}
	if err := cmd.prepareBootstrapGitToken(ctx, devsyConfig, source); err != nil {
		return nil, err
	}
	return source, nil
}

func (cmd *UpCmd) targetWorkspaceID(args []string) string {
	switch {
	case cmd.ID != "":
		return cmd.ID
	case len(args) > 0:
		_, name := file.IsLocalDir(args[0])
		return workspace2.ToID(name)
	default:
		return ""
	}
}

func (cmd *UpCmd) checkWorkspaceExisted(
	ctx context.Context,
	devsyConfig *config.Config,
	args []string,
) bool {
	id := cmd.targetWorkspaceID(args)
	if id == "" {
		return true
	}
	return workspace2.Exists(
		ctx,
		devsyConfig,
		workspace2.LookupOptions{ID: id, Owner: cmd.Owner},
	) != ""
}

func (cmd *UpCmd) hasPresentation() bool {
	return cmd.DisplayName != "" || cmd.SSHHostAlias != ""
}

func (cmd *UpCmd) validateTarget(
	devsyConfig *config.Config,
	id string,
	existed bool,
) error {
	if cmd.createOnly && existed {
		return fmt.Errorf("workspace %q already exists; choose an unused ID", id)
	}
	if err := cmd.checkNewWorkspaceID(devsyConfig, id, existed); err != nil {
		return err
	}
	return cmd.checkPresentation(devsyConfig, id, existed)
}

func (cmd *UpCmd) checkNewWorkspaceID(
	devsyConfig *config.Config,
	id string,
	existed bool,
) error {
	if existed || id == "" {
		return nil
	}
	return workspace2.ValidateNewWorkspaceID(devsyConfig, id, cmd.sshConfigLocation(devsyConfig))
}

func (cmd *UpCmd) checkPresentation(
	devsyConfig *config.Config,
	id string,
	existed bool,
) error {
	if existed || id == "" {
		if cmd.hasPresentation() {
			log.Warnf(
				"ignoring --%s and --%s: the workspace already exists, use 'devsy workspace edit'",
				names.DisplayName,
				names.SSHHostAlias,
			)
		}
		return nil
	}

	displayName := cmd.DisplayName
	if strings.TrimSpace(displayName) == "" {
		displayName = id
	}
	return workspace2.ValidatePresentation(
		devsyConfig,
		workspace2.PresentationCandidate{
			ID:           id,
			DisplayName:  displayName,
			SSHHostAlias: cmd.SSHHostAlias,
		},
		cmd.sshConfigLocation(devsyConfig),
	)
}

func (cmd *UpCmd) sshConfigLocation(devsyConfig *config.Config) workspace2.SSHConfigLocation {
	return workspace2.SSHConfigLocation{
		ConfigPath:  cmd.SSHConfigPath,
		IncludePath: devsyConfig.ContextOption(config.ContextOptionSSHConfigIncludePath),
	}
}

func (cmd *UpCmd) persistPresentation(
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	if !cmd.hasPresentation() {
		return nil
	}
	ws := client.WorkspaceConfig()
	if ws == nil {
		return nil
	}
	if ws.IsPlatform() {
		log.Warnf(
			"ignoring --%s and --%s: platform workspaces are managed by the platform",
			names.DisplayName,
			names.SSHHostAlias,
		)
		return nil
	}

	req := workspace2.PresentationRequest{
		DevsyConfig: devsyConfig,
		ID:          ws.ID,
		ExpectedUID: ws.UID,
	}
	if cmd.DisplayName != "" {
		req.DisplayName = &cmd.DisplayName
	}
	if cmd.SSHHostAlias != "" {
		req.SSHHostAlias = &cmd.SSHHostAlias
	}
	result, err := workspace2.EditPresentation(req)
	if err != nil {
		return err
	}

	ws.DisplayName = result.DisplayName
	ws.SSHHostAlias = result.SSHHostAlias
	return nil
}

func (cmd *UpCmd) postResolveWorkspace(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
	existed bool,
) error {
	cleanupOnFailure := func(err error) error {
		if existed {
			return err
		}
		// The caller's ctx is often cancelled (Ctrl-C), which would skip the delete.
		if deleteErr := deleteAfterFailedUp(context.WithoutCancel(ctx), client); deleteErr != nil {
			return errors.Join(err, fmt.Errorf("clean up workspace after failed up: %w", deleteErr))
		}
		return err
	}
	if existed {
		if err := cmd.detectComposeLimit(ctx, client); err != nil {
			return err
		}
	}
	if err := cmd.preflightWSLgClient(devsyConfig, client); err != nil {
		return cleanupOnFailure(err)
	}
	if err := cmd.prepareResolvedWorkspaceSecrets(ctx, devsyConfig, client); err != nil {
		return cleanupOnFailure(err)
	}
	if !existed {
		if err := cmd.validateResolvedID(devsyConfig, client); err != nil {
			return cleanupOnFailure(err)
		}
		if err := cmd.persistPresentation(devsyConfig, client); err != nil {
			return cleanupOnFailure(err)
		}
	}
	return nil
}

// cleanupTimeout bounds the delete that undoes a failed up.
const cleanupTimeout = 30 * time.Second

// deleteAfterFailedUp deletes gracefully first. Force is only the fallback: it
// removes local records even when the provider delete fails, so its success
// cannot confirm the machine is gone and the user is warned instead.
func deleteAfterFailedUp(ctx context.Context, client client2.BaseWorkspaceClient) error {
	gracefulCtx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	gracefulErr := client.Delete(gracefulCtx, client2.DeleteOptions{IgnoreNotFound: true})
	if gracefulErr == nil {
		return nil
	}

	forceCtx, cancelForce := context.WithTimeout(ctx, cleanupTimeout)
	defer cancelForce()
	forceErr := client.Delete(forceCtx, client2.DeleteOptions{Force: true, IgnoreNotFound: true})

	log.Warnf(
		"could not confirm deletion of workspace %s after failed up; %s may still exist "+
			"and need manual cleanup: %v",
		workspaceLabel(client), machineLabel(client), gracefulErr,
	)
	return forceErr
}

func workspaceLabel(client client2.BaseWorkspaceClient) string {
	if ws := client.WorkspaceConfig(); ws != nil && ws.ID != "" {
		return fmt.Sprintf("%q", ws.ID)
	}
	return "(unknown)"
}

func machineLabel(client client2.BaseWorkspaceClient) string {
	if ws := client.WorkspaceConfig(); ws != nil && ws.Machine.ID != "" {
		return fmt.Sprintf("machine %q", ws.Machine.ID)
	}
	return "its machine"
}

// createdByUs reports whether the resolved workspace carries the UID this call
// asked Resolve to create it with. Unknown config means unsure, so false.
func createdByUs(client client2.BaseWorkspaceClient, uid string) bool {
	ws := client.WorkspaceConfig()
	return ws != nil && uid != "" && ws.UID == uid
}

func (cmd *UpCmd) validateResolvedID(
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	ws := client.WorkspaceConfig()
	if ws == nil || ws.IsPlatform() {
		return nil
	}
	if err := cmd.checkNewWorkspaceID(devsyConfig, ws.ID, false); err != nil {
		return err
	}
	if strings.TrimSpace(cmd.DisplayName) != "" {
		return nil
	}

	// An edit could have claimed the default label while the workspace was resolving.
	return workspace2.WithPresentationLock(func() error {
		label, err := committedDisplayName(devsyConfig.DefaultContext, ws)
		if err != nil {
			return err
		}
		return workspace2.ValidatePresentation(
			devsyConfig,
			workspace2.PresentationCandidate{ID: ws.ID, DisplayName: label},
			workspace2.SSHConfigLocation{},
		)
	})
}

func committedDisplayName(context string, ws *provider2.Workspace) (string, error) {
	committed, err := provider2.LoadWorkspaceConfig(context, ws.ID)
	if errors.Is(err, os.ErrNotExist) {
		return ws.EffectiveDisplayName(), nil
	}
	if err != nil {
		return "", fmt.Errorf("load workspace %q: %w", ws.ID, err)
	}
	return committed.EffectiveDisplayName(), nil
}

func (cmd *UpCmd) prepareClientEnvironment(
	devsyConfig *config.Config,
	args []string,
	ctx context.Context,
) error {
	if err := mergeDevsyUpOptions(&cmd.CLIOptions); err != nil {
		return err
	}
	if cmd.InteractivePostStart {
		if err := cmd.validateInteractiveFlagConflicts(); err != nil {
			return err
		}
	}
	if err := cmd.validateInteractiveRoute(nil); err != nil {
		return err
	}
	if err := workspace2.ValidateID(cmd.ID); err != nil {
		return err
	}
	if err := cmd.preflightLocalValues(devsyConfig); err != nil {
		return err
	}
	return cmd.validateFromSnapshot(ctx, args)
}

// prepareResolvedWorkspaceSecrets discovers repository-owned project secrets
// using the workspace's resolved source and merges them with attached/explicit
// secrets. This must run after workspace2.Resolve.
func (cmd *UpCmd) prepareResolvedWorkspaceSecrets(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	projectSecrets, err := cmd.discoverWorkspaceProjectSecrets(ctx, client)
	if err != nil {
		return err
	}
	saveWorkspaceEnv, err := cmd.restoreWorkspaceEnv(client)
	if err != nil {
		return err
	}
	if err := cmd.prepareSecretsWithProject(ctx, devsyConfig, projectSecrets); err != nil {
		return err
	}
	return saveWorkspaceEnv()
}

func (cmd *UpCmd) discoverWorkspaceProjectSecrets(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
) (*projectSecretContext, error) {
	var source *provider2.WorkspaceSource
	if cmd.LimitedComposeProject == "" {
		state, err := netlimit.Load(client.Context(), client.Workspace())
		if err != nil {
			return nil, err
		}
		if cfg := client.WorkspaceConfig(); state == nil && cfg != nil {
			source = &cfg.Source
		}
	}
	return cmd.discoverProjectSecrets(ctx, source)
}

// ensureArgs returns args unchanged unless either --from-snapshot or --source is
// set and args is empty, in which case it synthesizes a placeholder arg.
func (cmd *UpCmd) ensureArgs(args []string) []string {
	if len(args) == 0 {
		if cmd.FromSnapshot != "" {
			return []string{cmd.FromSnapshot}
		}
		if cmd.Source != "" {
			return []string{cmd.Source}
		}
	}
	return args
}

func checkFeatures(raw string) error {
	if raw == "" {
		return nil
	}
	var features map[string]any
	if err := json.Unmarshal([]byte(raw), &features); err != nil {
		return fmt.Errorf("parse %s JSON: %w", names.Flag(names.Features), err)
	}
	if features == nil {
		return fmt.Errorf("%s must be a JSON object", names.Flag(names.Features))
	}
	return nil
}

func (cmd *UpCmd) restoreFeatures(workspace *provider2.Workspace) {
	if (cmd.AdditionalFeatures == "" || cmd.Desktop) && workspace != nil {
		cmd.AdditionalFeatures = workspace.DevContainerFeatures
	}
}

func (cmd *UpCmd) resolveParams(
	args []string, source *provider2.WorkspaceSource, devsyConfig *config.Config,
) workspace2.ResolveParams {
	return workspace2.ResolveParams{
		IDE:                 cmd.IDE,
		IDEOptions:          cmd.IDEOptions,
		Args:                args,
		DesiredID:           cmd.ID,
		CreateOnly:          cmd.createOnly,
		DesiredMachine:      cmd.Machine,
		ProviderUserOptions: cmd.ProviderOptions,
		MachineProfile:      cmd.MachineProfile,
		Expiry: &workspace2.ExpiryRequest{
			After:    cmd.ExpiresAfter,
			OnExpiry: cmd.OnExpiry,
		},
		ReconfigureProvider:  cmd.Reconfigure,
		DevContainerImage:    cmd.DevContainerImage,
		DevContainerFeatures: cmd.AdditionalFeatures,
		Desktop:              cmd.Desktop,
		DevContainerPath:     cmd.DevContainerPath,
		DevContainerID:       cmd.DevContainerID,
		DevContainerSource:   cmd.DevContainerSource,
		SSHConfigPath:        cmd.SSHConfigPath,
		SSHConfigIncludePath: devsyConfig.ContextOption(
			config.ContextOptionSSHConfigIncludePath,
		),
		Source:         source,
		Worktree:       cmd.worktree,
		Isolation:      cmd.Isolation,
		AllowImages:    cmd.AllowImages,
		ProviderNamed:  cmd.Provider != "",
		UID:            cmd.UID,
		ChangeLastUsed: true,
		Owner:          cmd.Owner,
	}
}

func (cmd *UpCmd) prepareSecretsWithProject(
	ctx context.Context,
	devsyConfig *config.Config,
	project *projectSecretContext,
) error {
	if err := mergeEnvFromFiles(&cmd.CLIOptions); err != nil {
		return err
	}
	if _, err := indexWorkspaceEnv(cmd.WorkspaceEnv); err != nil {
		return err
	}

	if err := cmd.appendSecretsFile(); err != nil {
		return err
	}

	if err := cmd.resolveStoredSecrets(ctx, devsyConfig, project); err != nil {
		return err
	}

	cmd.resolveFeatureSecretsFile()

	cmd.WorkspaceEnv = options2.InheritFromEnvironment(
		cmd.WorkspaceEnv,
		options2.GitIdentityEnvVars,
		"",
	)

	return nil
}

func (cmd *UpCmd) appendSecretsFile() error {
	if cmd.SecretsFile == "" {
		return nil
	}
	parsed, err := secrets.ParseSecretsFile(cmd.SecretsFile)
	if err != nil {
		return err
	}
	for k, v := range parsed {
		cmd.SecretsEnv = append(cmd.SecretsEnv, k+"="+v)
	}
	return nil
}

func (cmd *UpCmd) resolveFeatureSecretsFile() {
	if cmd.FeatureSecretsFile == "" {
		cmd.FeatureSecretsFile = os.Getenv("DEVCONTAINER_SECRETS_FILE")
	}
	if cmd.FeatureSecretsFile != "" {
		cmd.CLIOptions.FeatureSecretsFile = cmd.FeatureSecretsFile
	}
}

func (cmd *UpCmd) prepareBootstrapGitToken(
	ctx context.Context,
	devsyConfig *config.Config,
	source *provider2.WorkspaceSource,
) error {
	if cmd.GitTokenSecret == "" {
		return nil
	}
	resolver, err := secrets.NewResolverForConfig(devsyConfig, cmd.unlockOptions())
	if err != nil {
		return err
	}
	resolved, err := validateBootstrapSecretReference(ctx, resolver, cmd.GitTokenSecret)
	if err != nil {
		return err
	}
	gitToken, err := cmd.buildGitTokenForSource(resolved.Value, source)
	if err != nil {
		return err
	}
	cmd.GitToken = gitToken
	return nil
}

func (cmd *UpCmd) resolveStoredSecrets(
	ctx context.Context,
	devsyConfig *config.Config,
	project *projectSecretContext,
) error {
	requests, err := collectSecretRequests(cmd.Secrets, devsyConfig, project.attachedSecrets())
	if err != nil {
		return err
	}
	if !cmd.hasStoredValues(requests, devsyConfig) {
		return nil
	}

	if len(requests) == 0 && len(cmd.BuildSecretNames) == 0 {
		resolver, err := secrets.NewEnvironmentResolverForConfig(devsyConfig)
		if err != nil {
			return err
		}
		return cmd.applyEnvVars(ctx, devsyConfig, resolver)
	}
	return cmd.resolveWithStore(ctx, devsyConfig, project, requests)
}

func (cmd *UpCmd) resolveWithStore(
	ctx context.Context,
	devsyConfig *config.Config,
	project *projectSecretContext,
	requests []secretRequest,
) error {
	resolver, err := secrets.NewResolverForConfig(devsyConfig, cmd.unlockOptions())
	if err != nil {
		return err
	}
	if err := project.register(resolver); err != nil {
		return err
	}

	if err := cmd.applyLifecycleSecrets(ctx, requests, resolver); err != nil {
		return err
	}
	if err := cmd.applyEnvVars(ctx, devsyConfig, resolver); err != nil {
		return err
	}
	return cmd.applyBuildSecrets(ctx, resolver)
}

func (cmd *UpCmd) hasStoredValues(requests []secretRequest, devsyConfig *config.Config) bool {
	attachedEnvCount := 0
	if current := devsyConfig.Current(); current != nil {
		attachedEnvCount = len(current.EnvVars)
	}
	return len(requests) > 0 || len(cmd.EnvVars) > 0 || attachedEnvCount > 0 ||
		len(cmd.BuildSecretNames) > 0
}

func (cmd *UpCmd) applyLifecycleSecrets(
	ctx context.Context,
	requests []secretRequest,
	resolver *secrets.Resolver,
) error {
	for _, req := range requests {
		resolved, err := resolver.Resolve(ctx, req.ref)
		if err != nil {
			return err
		}
		if req.mount {
			cmd.SecretsMount = append(cmd.SecretsMount, req.target+"="+resolved.Value)
		} else {
			cmd.SecretsEnv = append(cmd.SecretsEnv, req.target+"="+resolved.Value)
			if req.session {
				cmd.TerminalSecretEnvNames = append(cmd.TerminalSecretEnvNames, req.target)
			}
		}
	}
	return nil
}

type envVarRequest struct {
	ref    secrets.SecretRef
	target string
	origin envVarRequestOrigin
}

type envVarRequestOrigin uint8

const (
	envVarAttached envVarRequestOrigin = iota
	envVarExplicit
)

func collectEnvVarRequests(flags []string, devsyConfig *config.Config) ([]envVarRequest, error) {
	explicit := make([]envVarRequest, 0, len(flags))
	explicitRefs := map[string]struct{}{}
	for _, entry := range flags {
		req, err := parseEnvVarRequest(entry)
		if err != nil {
			return nil, err
		}
		req.origin = envVarExplicit
		explicit = append(explicit, req)
		explicitRefs[req.ref.String()] = struct{}{}
	}
	implicit, err := attachedEnvVarRequests(devsyConfig, explicitRefs)
	if err != nil {
		return nil, err
	}
	sort.Slice(
		implicit,
		func(i, j int) bool { return implicit[i].ref.String() < implicit[j].ref.String() },
	)
	return append(implicit, explicit...), nil
}

func attachedEnvVarRequests(
	devsyConfig *config.Config,
	explicitRefs map[string]struct{},
) ([]envVarRequest, error) {
	implicit := make([]envVarRequest, 0)
	current := devsyConfig.Current()
	if current == nil {
		return implicit, nil
	}
	for _, name := range current.EnvVars {
		ref, err := secrets.ParseRef(name)
		if err != nil {
			return nil, fmt.Errorf("invalid attached environment variable %q: %w", name, err)
		}
		if !isLocalStoreRef(ref) {
			return nil, fmt.Errorf(
				"attached environment variable %q must use the local Devsy store",
				name,
			)
		}
		if _, overridden := explicitRefs[ref.String()]; overridden {
			continue
		}
		implicit = append(implicit, envVarRequest{
			ref: ref, target: ref.Name, origin: envVarAttached,
		})
	}
	return implicit, nil
}

func isLocalStoreRef(ref secrets.SecretRef) bool {
	return ref.Source == secrets.LocalSourceName &&
		(ref.Type == "" || ref.Type == secrets.LocalSourceName)
}

func validateEnvTarget(entry, name, target string, hasTarget bool) error {
	if hasTarget && target == "" {
		return fmt.Errorf(
			"invalid --env %q: target after %q= must not be empty",
			entry,
			name,
		)
	}
	if hasTarget && strings.Contains(target, "=") {
		return fmt.Errorf(
			"invalid --env %q: target %q must not contain =",
			entry,
			target,
		)
	}
	return nil
}

func parseEnvVarRequest(entry string) (envVarRequest, error) {
	name, target, hasTarget := strings.Cut(entry, "=")
	if err := validateEnvTarget(entry, name, target, hasTarget); err != nil {
		return envVarRequest{}, err
	}
	ref, err := secrets.ParseRef(name)
	if err != nil {
		return envVarRequest{}, err
	}
	if !isLocalStoreRef(ref) {
		return envVarRequest{}, fmt.Errorf(
			"--env only accepts Devsy-managed values; use --secret %s instead",
			name,
		)
	}
	if !hasTarget {
		target = ref.Name
	}
	return envVarRequest{ref: ref, target: target}, nil
}

func checkDuplicateEnvTargets(requests []envVarRequest) error {
	targets := map[string]secrets.SecretRef{}
	for _, req := range requests {
		if previous, ok := targets[req.target]; ok {
			if previous.String() != req.ref.String() {
				return fmt.Errorf(
					"environment variables %q and %q both target %q",
					previous.Name,
					req.ref.Name,
					req.target,
				)
			}
			return fmt.Errorf(
				"workspace environment variable %q is assigned more than once",
				req.target,
			)
		}
		targets[req.target] = req.ref
	}
	return nil
}

// applyEnvVars resolves attached and explicit entries from the local store. External
// sensitive sources intentionally use --secret instead: WorkspaceEnv rides in
// the setup argv and is process-list visible.
func (cmd *UpCmd) applyEnvVars(
	ctx context.Context,
	devsyConfig *config.Config,
	resolver *secrets.Resolver,
) error {
	requests, err := collectEnvVarRequests(cmd.EnvVars, devsyConfig)
	if err != nil {
		return err
	}
	base, err := indexWorkspaceEnv(cmd.WorkspaceEnv)
	if err != nil {
		return err
	}
	requests, err = filterWorkspaceEnvRequests(base, requests)
	if err != nil {
		return err
	}
	if err := checkDuplicateEnvTargets(requests); err != nil {
		return err
	}
	resolvedEnv := make([]resolvedEnvVar, 0, len(requests))
	for _, req := range requests {
		envVar, err := resolveEnvVarRequest(ctx, resolver, req)
		if err != nil {
			return err
		}
		resolvedEnv = append(resolvedEnv, resolvedEnvVar{assignment: envVar})
	}
	cmd.WorkspaceEnv, err = composeWorkspaceEnv(base, resolvedEnv)
	if err != nil {
		return err
	}
	return nil
}

func resolveEnvVarRequest(
	ctx context.Context,
	resolver *secrets.Resolver,
	req envVarRequest,
) (string, error) {
	resolved, err := resolver.ResolveEnvironment(ctx, req.ref)
	if err != nil {
		return "", err
	}
	if resolved.Sensitive {
		return "", fmt.Errorf(
			"%q is a secret and cannot be passed with --env (it would be visible in the process list); use --secret %s instead",
			req.ref.Name,
			req.ref.Name,
		)
	}
	return req.target + "=" + resolved.Value, nil
}

func (cmd *UpCmd) applyBuildSecrets(ctx context.Context, resolver *secrets.Resolver) error {
	if len(cmd.BuildSecretNames) == 0 {
		return nil
	}
	seen := map[string]string{}
	for _, existing := range cmd.BuildSecrets {
		if k, _, ok := strings.Cut(existing, "="); ok {
			seen[k] = existing
		}
	}
	built := append([]string(nil), cmd.BuildSecrets...)
	for _, value := range cmd.BuildSecretNames {
		ref, err := secrets.ParseRef(value)
		if err != nil {
			return err
		}
		if other, dup := seen[ref.Name]; dup {
			return fmt.Errorf(
				"build secrets %q and %q both use BuildKit id %q",
				other,
				ref.String(),
				ref.Name,
			)
		}
		seen[ref.Name] = ref.String()
		resolved, err := resolver.Resolve(ctx, ref)
		if err != nil {
			return err
		}
		built = append(built, ref.Name+"="+resolved.Value)
	}
	cmd.BuildSecrets = built
	return nil
}

func (cmd *UpCmd) buildGitTokenForSource(
	token string,
	source *provider2.WorkspaceSource,
) (*provider2.GitToken, error) {
	host := ""
	if source != nil && source.GitRepository != "" {
		host = gitHostFromSource(source.GitRepository)
	}
	if host == "" {
		host = gitHostFromSource(cmd.Source)
	}
	if host == "" {
		return nil, fmt.Errorf(
			"cannot use --git-token: workspace source %q has no HTTP(S) host to scope the token to",
			cmd.Source,
		)
	}
	username := cmd.GitTokenUsername
	if username == "" {
		username = gitTokenUsernameForHost(host)
	}
	return &provider2.GitToken{Host: host, Username: username, Token: token}, nil
}

// gitHostFromSource returns the host of an HTTP(S) git source, or "". A git
// token is only usable over HTTP(S), so non-HTTP(S) schemes yield "".
func gitHostFromSource(source string) string {
	s := strings.TrimPrefix(source, "git:")
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return u.Host
}

func gitTokenUsernameForHost(host string) string {
	if strings.Contains(host, "gitlab") {
		return "oauth2"
	}
	return "x-access-token"
}

type secretRequest struct {
	ref     secrets.SecretRef
	target  string
	mount   bool
	session bool
}

// collectSecretRequests merges context/project bindings with secret flags;
// explicit flags override automatic bindings for the same reference.
func collectSecretRequests(
	flags []string,
	devsyConfig *config.Config,
	projectSecrets []string,
) ([]secretRequest, error) {
	byName := map[string]secretRequest{}

	var attached []string
	if ctxConfig := devsyConfig.Contexts[devsyConfig.DefaultContext]; ctxConfig != nil {
		attached = ctxConfig.Secrets
	}
	if err := addSecretBindings(byName, attached, "attached"); err != nil {
		return nil, err
	}
	if err := addSecretBindings(byName, projectSecrets, "project"); err != nil {
		return nil, err
	}
	if err := addSecretFlags(byName, flags); err != nil {
		return nil, err
	}

	requests := sortedSecretRequests(byName)
	if err := checkDuplicateTargets(requests); err != nil {
		return nil, err
	}
	return requests, nil
}

func addSecretBindings(
	byName map[string]secretRequest,
	values []string,
	kind string,
) error {
	for _, value := range values {
		ref, err := secrets.ParseRef(value)
		if err != nil {
			return fmt.Errorf("invalid %s secret %q: %w", kind, value, err)
		}
		existing := byName[ref.String()]
		byName[ref.String()] = secretRequest{
			ref: ref, target: ref.Name,
			session: kind == "attached" || existing.session,
		}
	}
	return nil
}

func addSecretFlags(byName map[string]secretRequest, values []string) error {
	for _, value := range values {
		req, err := parseSecretFlag(value)
		if err != nil {
			return err
		}
		if attached, ok := byName[req.ref.String()]; ok && !req.mount {
			req.session = attached.session
		}
		byName[req.ref.String()] = req
	}
	return nil
}

func sortedSecretRequests(byName map[string]secretRequest) []secretRequest {
	requests := make([]secretRequest, 0, len(byName))
	for _, req := range byName {
		requests = append(requests, req)
	}
	sort.Slice(requests, func(i, j int) bool {
		return requests[i].ref.String() < requests[j].ref.String()
	})
	return requests
}

func checkDuplicateTargets(requests []secretRequest) error {
	envTargets := map[string]string{}
	mountTargets := map[string]string{}
	for _, req := range requests {
		if req.mount {
			if other, dup := mountTargets[req.target]; dup {
				return fmt.Errorf(
					"secrets %q and %q both mount to target %q; give one a distinct target=",
					other, req.ref.String(), req.target,
				)
			}
			mountTargets[req.target] = req.ref.String()
		} else {
			if other, dup := envTargets[req.target]; dup {
				return fmt.Errorf(
					"secrets %q and %q both inject to environment variable %q; give one a distinct target=",
					other,
					req.ref.String(),
					req.target,
				)
			}
			envTargets[req.target] = req.ref.String()
		}
	}
	return nil
}

func parseSecretFlag(entry string) (secretRequest, error) {
	parts := strings.Split(entry, ",")
	ref, err := secrets.ParseRef(parts[0])
	if err != nil {
		return secretRequest{}, err
	}
	req := secretRequest{ref: ref}

	for _, opt := range parts[1:] {
		key, value, ok := strings.Cut(opt, "=")
		if !ok {
			return secretRequest{}, fmt.Errorf(
				"invalid secret option %q, expected key=value",
				opt,
			)
		}
		if err := req.applyOption(key, value); err != nil {
			return secretRequest{}, err
		}
	}

	if req.target == "" {
		req.target = req.ref.Name
	}
	return req, nil
}

func (req *secretRequest) applyOption(key, value string) error {
	switch key {
	case "type":
		switch value {
		case "env":
			req.mount = false
		case "mount":
			req.mount = true
		default:
			return fmt.Errorf("invalid secret type %q, expected env or mount", value)
		}
	case "target":
		if value == "" {
			return fmt.Errorf("secret option target must not be empty")
		}
		req.target = value
	default:
		return fmt.Errorf("invalid secret option %q, expected type or target", key)
	}
	return nil
}

func (cmd *UpCmd) parseWorkspaceSource() (*provider2.WorkspaceSource, error) {
	source, err := cmd.resolveExplicitSource()
	if err != nil {
		return nil, err
	}
	if source != nil {
		return source, nil
	}

	if cmd.Source == "" {
		return nil, nil
	}

	source = provider2.ParseWorkspaceSource(cmd.Source)
	if source == nil {
		return nil, fmt.Errorf("workspace source is missing")
	}

	return source, nil
}

func (cmd *UpCmd) resolveExplicitSource() (*provider2.WorkspaceSource, error) {
	if cmd.FromSnapshot == "" {
		return nil, nil
	}
	sourceStr, devContainerSource, err := snapshotpkg.RestoreComposition(cmd.FromSnapshot)
	if err != nil {
		return nil, fmt.Errorf("parse --from-snapshot ref: %w", err)
	}
	cmd.DevContainerSource = devContainerSource

	if cmd.ID == "" {
		ref, err := snapshotpkg.ParseRef(cmd.FromSnapshot)
		if err != nil {
			return nil, fmt.Errorf("parse --from-snapshot ref: %w", err)
		}
		cmd.ID = ref.WorkspaceID
	}

	source := provider2.ParseWorkspaceSource(sourceStr)
	if source == nil {
		return nil, fmt.Errorf(
			"compose workspace source from --from-snapshot: unexpected source %q",
			sourceStr,
		)
	}
	return source, nil
}

func (cmd *UpCmd) validateFromSnapshot(ctx context.Context, args []string) error {
	if cmd.FromSnapshot == "" {
		return nil
	}
	if cmd.Source != "" || (len(args) > 0 && args[0] != "") {
		return fmt.Errorf("cannot combine --from-snapshot with an explicit source")
	}
	manifest, err := snapshotpkg.PullManifest(ctx, cmd.FromSnapshot)
	if err != nil {
		return fmt.Errorf("validate --from-snapshot ref: %w", err)
	}
	return cmd.applyFromSnapshotOverrides(manifest)
}

func (cmd *UpCmd) applyFromSnapshotOverrides(manifest *snapshotpkg.Manifest) error {
	runArgs, err := manifest.RunArgs()
	if err != nil {
		return fmt.Errorf("read --from-snapshot run args: %w", err)
	}
	cmd.RunArgs = runArgs

	containerEnv, err := manifest.ContainerEnv()
	if err != nil {
		return fmt.Errorf("read --from-snapshot container env: %w", err)
	}
	cmd.ContainerEnv = containerEnv

	if cmd.RemoteUser == "" {
		cmd.RemoteUser = manifest.RemoteUser()
	}
	return nil
}

func (cmd *UpCmd) resolveSSHConfig(devsyConfig *config.Config) {
	if cmd.SSHConfigPath == "" {
		cmd.SSHConfigPath = devsyConfig.ContextOption(config.ContextOptionSSHConfigPath)
	}
}
