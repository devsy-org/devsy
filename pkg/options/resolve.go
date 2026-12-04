package options

import (
	"context"
	"fmt"
	"maps"
	"os"
	"reflect"
	"strings"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/options/resolver"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/types"
)

// ResolveMachineRequest is the input to ResolveAndSaveOptionsMachine.
type ResolveMachineRequest struct {
	DevConfig       *config.Config
	ProviderConfig  *provider.ProviderConfig
	OriginalMachine *provider.Machine
	UserOptions     map[string]string
}

func ResolveAndSaveOptionsMachine(
	ctx context.Context,
	req ResolveMachineRequest,
) (*provider.Machine, error) {
	devConfig, providerConfig := req.DevConfig, req.ProviderConfig
	originalMachine, userOptions := req.OriginalMachine, req.UserOptions
	if originalMachine == nil {
		return nil, fmt.Errorf("originalMachine cannot be nil")
	}
	// reload config
	machine, err := provider.LoadMachineConfig(originalMachine.Context, originalMachine.ID)
	if err != nil {
		return originalMachine, err
	}

	// resolve devconfig options
	var beforeConfigOptions map[string]config.OptionValue
	if machine != nil {
		beforeConfigOptions = machine.Provider.Options
	}

	// get binary paths
	binaryPaths, err := provider.GetBinaries(devConfig.DefaultContext, providerConfig)
	if err != nil {
		return nil, err
	}

	// resolve options
	resolvedOptions, _, err := resolver.New(
		userOptions,
		provider.Merge(provider.ToOptionsMachine(machine), binaryPaths),
		resolver.WithResolveLocal(),
	).Resolve(
		ctx,
		devConfig.DynamicProviderOptionDefinitions(providerConfig.Name),
		providerConfig.Options,
		provider.CombineOptions(nil, machine, devConfig.ProviderOptions(providerConfig.Name)),
	)
	if err != nil {
		return nil, err
	}

	// remove global options
	filterResolvedOptions(resolvedOptions, resolvedOptionScope{
		beforeConfigOptions: beforeConfigOptions,
		providerValues:      devConfig.ProviderOptions(providerConfig.Name),
		providerOptions:     providerConfig.Options,
		userOptions:         userOptions,
	})

	// save machine config
	if machine != nil {
		if err := saveMachineIfChanged(machine, beforeConfigOptions, resolvedOptions); err != nil {
			return machine, err
		}
	}

	return machine, nil
}

func saveMachineIfChanged(
	machine *provider.Machine,
	beforeConfigOptions, resolvedOptions map[string]config.OptionValue,
) error {
	machine.Provider.Options = resolvedOptions
	if reflect.DeepEqual(beforeConfigOptions, machine.Provider.Options) {
		return nil
	}

	return provider.SaveMachineConfig(machine)
}

// ResolveWorkspaceRequest carries the inputs of ResolveAndSaveOptionsWorkspace.
type ResolveWorkspaceRequest struct {
	DevConfig         *config.Config
	ProviderConfig    *provider.ProviderConfig
	OriginalWorkspace *provider.Workspace
	UserOptions       map[string]string
	Options           []resolver.Option
}

func ResolveAndSaveOptionsWorkspace(
	ctx context.Context,
	req ResolveWorkspaceRequest,
) (*provider.Workspace, error) {
	devConfig, providerConfig, originalWorkspace := req.DevConfig, req.ProviderConfig, req.OriginalWorkspace
	userOptions, options := req.UserOptions, req.Options
	if originalWorkspace == nil {
		return nil, fmt.Errorf("originalWorkspace cannot be nil")
	}
	// reload config
	workspace, err := provider.LoadWorkspaceConfig(originalWorkspace.Context, originalWorkspace.ID)
	if err != nil {
		return originalWorkspace, err
	}
	if workspace == nil {
		return nil, fmt.Errorf("failed to load workspace config: workspace not found")
	}

	// resolve devconfig options
	beforeConfigOptions := workspace.Provider.Options

	// get binary paths
	binaryPaths, err := provider.GetBinaries(devConfig.DefaultContext, providerConfig)
	if err != nil {
		return nil, err
	}
	options = append(options, resolver.WithResolveLocal())

	// resolve options
	resolvedOptions, _, err := resolver.New(
		userOptions,
		provider.Merge(provider.ToOptionsWorkspace(workspace), binaryPaths),
		options...,
	).Resolve(
		ctx,
		devConfig.DynamicProviderOptionDefinitions(providerConfig.Name),
		providerConfig.Options,
		provider.CombineOptions(workspace, nil, devConfig.ProviderOptions(providerConfig.Name)),
	)
	if err != nil {
		return nil, err
	}

	// remove global options
	filterResolvedOptions(resolvedOptions, resolvedOptionScope{
		beforeConfigOptions: beforeConfigOptions,
		providerValues:      devConfig.ProviderOptions(providerConfig.Name),
		providerOptions:     providerConfig.Options,
		userOptions:         userOptions,
	})

	// save workspace config
	workspace.Provider.Options = resolvedOptions
	if !reflect.DeepEqual(beforeConfigOptions, workspace.Provider.Options) {
		err = provider.SaveWorkspaceConfig(workspace)
		if err != nil {
			return workspace, err
		}
	}

	return workspace, nil
}

// RefreshWorkspaceRequest carries the inputs of RefreshWorkspaceOptions.
type RefreshWorkspaceRequest struct {
	DevConfig         *config.Config
	ProviderConfig    *provider.ProviderConfig
	OriginalWorkspace *provider.Workspace
	UserOptionsRaw    []string
	Reconfigure       bool
	UpdateInstance    func(context.Context) error
}

// RefreshWorkspaceOptions parses raw user options, resolves and saves workspace
// options, and optionally invokes req.UpdateInstance when req.Reconfigure is set.
func RefreshWorkspaceOptions(
	ctx context.Context,
	req RefreshWorkspaceRequest,
) (*provider.Workspace, error) {
	userOptions, err := provider.ParseOptions(req.UserOptionsRaw)
	if err != nil {
		return nil, fmt.Errorf("parse options: %w", err)
	}

	workspace, err := ResolveAndSaveOptionsWorkspace(ctx, ResolveWorkspaceRequest{
		DevConfig:         req.DevConfig,
		ProviderConfig:    req.ProviderConfig,
		OriginalWorkspace: req.OriginalWorkspace,
		UserOptions:       userOptions,
		Options:           []resolver.Option{resolver.WithResolveSubOptions()},
	})
	if err != nil {
		return nil, err
	}

	if req.Reconfigure && req.UpdateInstance != nil {
		if err := req.UpdateInstance(ctx); err != nil {
			return nil, err
		}
	}

	return workspace, nil
}

// ResolveOptionsRequest carries the inputs of ResolveOptions.
type ResolveOptionsRequest struct {
	DevConfig      *config.Config
	ProviderConfig *provider.ProviderConfig
	UserOptions    map[string]string
	SkipRequired   bool
	SkipSubOptions bool
	SingleMachine  *bool
}

func ResolveOptions(
	ctx context.Context,
	req ResolveOptionsRequest,
) (*config.Config, error) {
	devConfig, providerConfig, userOptions := req.DevConfig, req.ProviderConfig, req.UserOptions
	skipRequired, skipSubOptions, singleMachine := req.SkipRequired, req.SkipSubOptions, req.SingleMachine
	if devConfig == nil {
		return nil, nil
	}

	// get binary paths
	binaryPaths, err := provider.GetBinaries(devConfig.DefaultContext, providerConfig)
	if err != nil {
		return nil, err
	}

	resolverOpts := []resolver.Option{
		resolver.WithResolveGlobal(),
		resolver.WithSkipRequired(skipRequired),
	}
	if !skipSubOptions {
		resolverOpts = append(resolverOpts, resolver.WithResolveSubOptions())
	}

	// create new resolver
	resolve := resolver.New(
		userOptions,
		provider.Merge(
			provider.GetBaseEnvironment(devConfig.DefaultContext, providerConfig.Name),
			binaryPaths,
		),
		resolverOpts...,
	)

	// loop and resolve options, as soon as we encounter a new dynamic option it will get filled
	resolvedOptionValues, dynamicOptionDefinitions, err := resolve.Resolve(
		ctx,
		nil,
		providerConfig.Options,
		devConfig.ProviderOptions(providerConfig.Name),
	)
	if err != nil {
		return nil, err
	}

	return applyResolvedProviderOptions(devConfig, applyResolvedProviderOptionsParams{
		providerName:             providerConfig.Name,
		resolvedOptionValues:     resolvedOptionValues,
		dynamicOptionDefinitions: dynamicOptionDefinitions,
		singleMachine:            singleMachine,
	}), nil
}

type applyResolvedProviderOptionsParams struct {
	providerName             string
	resolvedOptionValues     map[string]config.OptionValue
	dynamicOptionDefinitions config.OptionDefinitions
	singleMachine            *bool
}

// applyResolvedProviderOptions clones devConfig and records the resolved
// option values, dynamic option definitions, and single-machine setting for
// the given provider.
func applyResolvedProviderOptions(
	devConfig *config.Config,
	p applyResolvedProviderOptionsParams,
) *config.Config {
	devConfig = config.CloneConfig(devConfig)
	if devConfig.Current().Providers == nil {
		devConfig.Current().Providers = map[string]*config.ProviderConfig{}
	}
	if devConfig.Current().Providers[p.providerName] == nil {
		devConfig.Current().Providers[p.providerName] = &config.ProviderConfig{}
	}

	providerCfg := devConfig.Current().Providers[p.providerName]
	providerCfg.Options = map[string]config.OptionValue{}
	maps.Copy(providerCfg.Options, p.resolvedOptionValues)

	providerCfg.DynamicOptions = config.OptionDefinitions{}
	maps.Copy(providerCfg.DynamicOptions, p.dynamicOptionDefinitions)
	if p.singleMachine != nil {
		providerCfg.SingleMachine = *p.singleMachine
	}

	return devConfig
}

// ResolveAgentConfig resolves and returns the complete agent configuration for a provider.
// It merges configuration from the provider, workspace, machine, and devConfig, resolving
// all dynamic values and setting appropriate defaults for agent paths, Docker settings,
// Kubernetes settings, and credentials.
//
// Parameters:
//   - devConfig: The Devsy configuration containing global settings
//   - providerConfig: The provider's configuration
//   - workspace: The workspace configuration (can be nil for machine-only operations)
//   - machine: The machine configuration (can be nil for workspace-only operations)
//
// Returns a fully resolved ProviderAgentConfig ready for use by the agent.
func ResolveAgentConfig(
	devConfig *config.Config,
	providerConfig *provider.ProviderConfig,
	workspace *provider.Workspace,
	machine *provider.Machine,
) provider.ProviderAgentConfig {
	if providerConfig == nil || devConfig == nil {
		return provider.ProviderAgentConfig{}
	}
	options := provider.ToOptions(
		workspace,
		machine,
		devConfig.ProviderOptions(providerConfig.Name),
	)
	agentConfig := providerConfig.Agent

	resolveAgentBaseConfig(&agentConfig, options, devConfig)
	if agentConfig.Driver == provider.ExternalDriver && agentConfig.External.ImageBackend == "" {
		agentConfig.External.ImageBackend = provider.DockerDriver
	}
	resolveAgentDockerConfig(&agentConfig, options)
	resolveAgentKubernetesConfig(&agentConfig, options)
	resolveAgentAppleConfig(&agentConfig, options)
	resolveAgentMicrosandboxConfig(&agentConfig, options)
	resolveAgentPathAndURL(&agentConfig, options, devConfig)
	resolveAgentCredentials(&agentConfig, options, devConfig)

	return agentConfig
}

func resolveAgentBaseConfig(
	agentConfig *provider.ProviderAgentConfig,
	options map[string]string,
	devConfig *config.Config,
) {
	agentConfig.Dockerless.Image = resolver.ResolveDefaultValue(
		agentConfig.Dockerless.Image,
		options,
	)
	agentConfig.Dockerless.Disabled = types.StrBool(
		resolver.ResolveDefaultValue(string(agentConfig.Dockerless.Disabled), options),
	)
	agentConfig.Dockerless.IgnorePaths = resolver.ResolveDefaultValue(
		agentConfig.Dockerless.IgnorePaths,
		options,
	)
	agentConfig.Dockerless.RegistryCache = devConfig.ContextOption(
		config.ContextOptionRegistryCache,
	)
	agentConfig.Driver = resolver.ResolveDefaultValue(agentConfig.Driver, options)
	agentConfig.Local = types.StrBool(
		resolver.ResolveDefaultValue(string(agentConfig.Local), options),
	)
}

func resolveAgentDockerConfig(
	agentConfig *provider.ProviderAgentConfig,
	options map[string]string,
) {
	agentConfig.Docker.Path = resolver.ResolveDefaultValue(agentConfig.Docker.Path, options)
	agentConfig.Docker.Elevation = resolver.ResolveDefaultValue(
		agentConfig.Docker.Elevation,
		options,
	)
	agentConfig.Docker.Builder = resolver.ResolveDefaultValue(agentConfig.Docker.Builder, options)
	agentConfig.Docker.Install = types.StrBool(
		resolver.ResolveDefaultValue(string(agentConfig.Docker.Install), options),
	)
	agentConfig.Docker.ConfigureDaemon = types.StrBool(
		resolver.ResolveDefaultValue(string(agentConfig.Docker.ConfigureDaemon), options),
	)
	agentConfig.Docker.Env = resolver.ResolveDefaultValues(agentConfig.Docker.Env, options)
}

func resolveAgentKubernetesConfig(
	agentConfig *provider.ProviderAgentConfig,
	options map[string]string,
) {
	k8s := &agentConfig.Kubernetes
	k8s.KubernetesContext = resolver.ResolveDefaultValue(k8s.KubernetesContext, options)
	k8s.KubernetesConfig = resolver.ResolveDefaultValue(k8s.KubernetesConfig, options)
	k8s.KubernetesNamespace = resolver.ResolveDefaultValue(k8s.KubernetesNamespace, options)
	k8s.Architecture = resolver.ResolveDefaultValue(k8s.Architecture, options)
	k8s.ImageConfigFile = resolver.ResolveDefaultValue(k8s.ImageConfigFile, options)
	k8s.InactivityTimeout = resolver.ResolveDefaultValue(k8s.InactivityTimeout, options)
	k8s.StorageClass = resolver.ResolveDefaultValue(k8s.StorageClass, options)
	k8s.PvcAccessMode = resolver.ResolveDefaultValue(k8s.PvcAccessMode, options)
	k8s.PvcAnnotations = resolver.ResolveDefaultValue(k8s.PvcAnnotations, options)
	k8s.NodeSelector = resolver.ResolveDefaultValue(k8s.NodeSelector, options)
	k8s.Resources = resolver.ResolveDefaultValue(k8s.Resources, options)
	k8s.WorkspaceVolumeMount = resolver.ResolveDefaultValue(k8s.WorkspaceVolumeMount, options)
	k8s.PodManifestTemplate = resolver.ResolveDefaultValue(k8s.PodManifestTemplate, options)
	k8s.Labels = resolver.ResolveDefaultValue(k8s.Labels, options)
	k8s.StrictSecurity = resolver.ResolveDefaultValue(k8s.StrictSecurity, options)
	k8s.AgentSecurityContext = resolver.ResolveDefaultValue(k8s.AgentSecurityContext, options)
	k8s.CreateNamespace = resolver.ResolveDefaultValue(k8s.CreateNamespace, options)
	k8s.ClusterRole = resolver.ResolveDefaultValue(k8s.ClusterRole, options)
	k8s.ServiceAccount = resolver.ResolveDefaultValue(k8s.ServiceAccount, options)
	k8s.PodTimeout = resolver.ResolveDefaultValue(k8s.PodTimeout, options)
	k8s.KubernetesPullSecretsEnabled = resolver.ResolveDefaultValue(
		k8s.KubernetesPullSecretsEnabled,
		options,
	)
	k8s.DiskSize = resolver.ResolveDefaultValue(k8s.DiskSize, options)
	k8s.AgentInstallPath = resolver.ResolveDefaultValue(k8s.AgentInstallPath, options)
	k8s.KubernetesUserNamespaces = resolver.ResolveDefaultValue(
		k8s.KubernetesUserNamespaces,
		options,
	)
}

func resolveAgentAppleConfig(
	agentConfig *provider.ProviderAgentConfig,
	options map[string]string,
) {
	agentConfig.Apple.Path = resolver.ResolveDefaultValue(agentConfig.Apple.Path, options)
	agentConfig.Apple.Rosetta = types.StrBool(
		resolver.ResolveDefaultValue(string(agentConfig.Apple.Rosetta), options),
	)
	agentConfig.Apple.Env = resolver.ResolveDefaultValues(agentConfig.Apple.Env, options)
}

func resolveAgentMicrosandboxConfig(
	agentConfig *provider.ProviderAgentConfig,
	options map[string]string,
) {
	agentConfig.Microsandbox.Memory = resolver.ResolveDefaultValue(
		agentConfig.Microsandbox.Memory,
		options,
	)
	agentConfig.Microsandbox.CPUs = resolver.ResolveDefaultValue(
		agentConfig.Microsandbox.CPUs,
		options,
	)
	agentConfig.Microsandbox.MaxMemory = resolver.ResolveDefaultValue(
		agentConfig.Microsandbox.MaxMemory,
		options,
	)
	agentConfig.Microsandbox.MaxCPUs = resolver.ResolveDefaultValue(
		agentConfig.Microsandbox.MaxCPUs,
		options,
	)
	agentConfig.Microsandbox.Ephemeral = types.StrBool(
		resolver.ResolveDefaultValue(string(agentConfig.Microsandbox.Ephemeral), options),
	)
	agentConfig.Microsandbox.BlockEgress = types.StrBool(
		resolver.ResolveDefaultValue(string(agentConfig.Microsandbox.BlockEgress), options),
	)
	agentConfig.Microsandbox.WorkspaceHostPermissions = resolver.ResolveDefaultValue(
		agentConfig.Microsandbox.WorkspaceHostPermissions,
		options,
	)
	agentConfig.Microsandbox.WorkspaceStatVirtualization = resolver.ResolveDefaultValue(
		agentConfig.Microsandbox.WorkspaceStatVirtualization,
		options,
	)
	agentConfig.Microsandbox.Storage = resolver.ResolveDefaultValue(
		agentConfig.Microsandbox.Storage,
		options,
	)
}

func resolveAgentPathAndURL(
	agentConfig *provider.ProviderAgentConfig,
	options map[string]string,
	devConfig *config.Config,
) {
	agentConfig.DataPath = resolver.ResolveDefaultValue(agentConfig.DataPath, options)
	agentConfig.Path = resolver.ResolveDefaultValue(agentConfig.Path, options)
	if agentConfig.Path == "" && strings.EqualFold(string(agentConfig.Local), "true") {
		// Try to use the current executable path for local agent
		// Error is silently handled as we have a fallback to RemoteDevsyHelperLocation
		if execPath, err := os.Executable(); err == nil {
			agentConfig.Path = execPath
		}
	}
	if agentConfig.Path == "" {
		agentConfig.Path = config.RemoteDevsyHelperLocation
	}
	agentConfig.DownloadURL = resolver.ResolveDefaultValue(agentConfig.DownloadURL, options)
	if agentConfig.DownloadURL == "" {
		agentConfig.DownloadURL = resolveAgentDownloadURL(devConfig)
	}
	agentConfig.Timeout = resolver.ResolveDefaultValue(agentConfig.Timeout, options)
	agentConfig.ContainerTimeout = resolver.ResolveDefaultValue(
		agentConfig.ContainerTimeout,
		options,
	)
}

func resolveAgentCredentials(
	agentConfig *provider.ProviderAgentConfig,
	options map[string]string,
	devConfig *config.Config,
) {
	agentConfig.InjectGitCredentials = types.StrBool(
		resolver.ResolveDefaultValue(string(agentConfig.InjectGitCredentials), options),
	)
	if devConfig.ContextOption(config.ContextOptionSSHInjectGitCredentials) != "" {
		agentConfig.InjectGitCredentials = types.StrBool(
			devConfig.ContextOption(config.ContextOptionSSHInjectGitCredentials),
		)
	}
	agentConfig.InjectDockerCredentials = types.StrBool(
		resolver.ResolveDefaultValue(string(agentConfig.InjectDockerCredentials), options),
	)
	if dockerCredOpt := devConfig.ContextOption(
		config.ContextOptionSSHInjectDockerCredentials,
	); dockerCredOpt != "" {
		agentConfig.InjectDockerCredentials = types.StrBool(dockerCredOpt)
	}
}

// resolveAgentDownloadURL resolves the agent download URL (env -> context -> default).
func resolveAgentDownloadURL(devConfig *config.Config) string {
	devsyAgentURL := os.Getenv(config.EnvAgentURL)
	if devsyAgentURL != "" {
		return strings.TrimRight(devsyAgentURL, "/") + "/"
	}

	contextAgentOption, ok := devConfig.Current().Options[config.ContextOptionAgentURL]
	if ok && contextAgentOption.Value != "" {
		return strings.TrimRight(contextAgentOption.Value, "/") + "/"
	}

	return config.DefaultAgentDownloadURL()
}

// resolvedOptionScope holds the option sources that decide which resolved
// options are removed.
type resolvedOptionScope struct {
	beforeConfigOptions map[string]config.OptionValue
	providerValues      map[string]config.OptionValue
	providerOptions     map[string]*types.Option
	userOptions         map[string]string
}

func filterResolvedOptions(
	resolvedOptions map[string]config.OptionValue,
	scope resolvedOptionScope,
) {
	for k := range resolvedOptions {
		if shouldRemoveResolvedOption(
			removeResolvedOptionParams{k: k, resolvedOptionScope: scope},
		) {
			delete(resolvedOptions, k)
		}
	}
}

type removeResolvedOptionParams struct {
	k string
	resolvedOptionScope
}

func shouldRemoveResolvedOption(p removeResolvedOptionParams) bool {
	if keptByUserOrBefore(p.k, p.userOptions, p.beforeConfigOptions) {
		return false
	}

	if _, ok := p.providerValues[p.k]; !ok {
		return false
	}

	return isGlobalOption(p.providerOptions, p.k)
}

func keptByUserOrBefore(
	k string,
	userOptions map[string]string,
	beforeConfigOptions map[string]config.OptionValue,
) bool {
	if userOptions != nil {
		if _, ok := userOptions[k]; ok {
			return true
		}
	}

	if beforeConfigOptions != nil {
		if _, ok := beforeConfigOptions[k]; ok {
			return true
		}
	}

	return false
}

func isGlobalOption(providerOptions map[string]*types.Option, k string) bool {
	return providerOptions != nil && providerOptions[k] != nil && providerOptions[k].Global
}
