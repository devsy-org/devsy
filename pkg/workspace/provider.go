package workspace

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/devsy-org/devsy/internal/options/resolver"
	"github.com/devsy-org/devsy/internal/platform"
	"github.com/devsy-org/devsy/internal/types"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

var ErrNoWorkspaceFound = errors.New("no workspace found")

type ProviderWithOptions struct {
	Config     *provider.ProviderConfig `json:"config,omitempty"`
	State      *config.ProviderConfig   `json:"state,omitempty"`
	Status     provider.InitState       `json:"status,omitempty"`
	Deprecated bool                     `json:"deprecated,omitempty"`
	NeedsDevsy string                   `json:"needsDevsy,omitempty"`
}

type ProviderParams struct {
	DevsyConfig  *config.Config
	ProviderName string
	Raw          []byte
	Source       *provider.ProviderSource
	KeepOptions  bool
}

// LoadProviders loads all known providers for the given context.
func LoadProviders(
	devsyConfig *config.Config,
) (*ProviderWithOptions, map[string]*ProviderWithOptions, error) {
	defaultContext := devsyConfig.Current()
	retProviders, err := LoadAllProviders(devsyConfig)
	if err != nil {
		return nil, nil, err
	}

	if defaultContext.DefaultProvider == "" {
		return nil, nil, fmt.Errorf("no default provider found")
	}
	if retProviders[defaultContext.DefaultProvider] == nil {
		return nil, nil, fmt.Errorf(
			"provider with name %s not found",
			defaultContext.DefaultProvider,
		)
	}

	defaultProvider := retProviders[defaultContext.DefaultProvider]
	if defaultProvider.NeedsDevsy != "" {
		log.Warnf(
			"Provider %s %s needs Devsy %s, and this is Devsy %s. "+
				"Update Devsy, or go back with 'devsy provider rollback %s'.",
			defaultContext.DefaultProvider,
			defaultProvider.Config.Version,
			defaultProvider.NeedsDevsy,
			strings.TrimPrefix(runningDevsyVersion(), "v"),
			defaultContext.DefaultProvider,
		)
	}

	return defaultProvider, retProviders, nil
}

func unmetRequirement(providerConfig *provider.ProviderConfig) string {
	versionRange := providerConfig.Requires.DevsyRange()
	ok, err := provider.SatisfiesDevsyRange(versionRange, runningDevsyVersion())
	if err != nil || ok {
		return ""
	}
	return versionRange
}

func LoadAllProviders(
	devsyConfig *config.Config,
) (map[string]*ProviderWithOptions, error) {
	retProviders := map[string]*ProviderWithOptions{}

	loadConfiguredProviders(devsyConfig, retProviders)

	if err := loadUnconfiguredProviders(devsyConfig, retProviders); err != nil {
		return nil, err
	}

	for name, entry := range retProviders {
		if entry.Config != nil {
			options := provider.ToOptions(nil, nil, devsyConfig.ProviderOptions(entry.Config.Name))
			driver := resolver.ResolveDefaultValue(entry.Config.Agent.Driver, options)
			entry.Deprecated = driver == provider.MicrosandboxDriver
			entry.NeedsDevsy = unmetRequirement(entry.Config)
		}
		status, err := provider.ResolveInitState(devsyConfig.DefaultContext, name, entry.State)
		if err != nil {
			log.Warnf("error resolving init state for provider %s: %v", name, err)
			// Never leave Status empty: an unset value renders as a blank
			// column and is dropped from JSON by omitempty.
			if entry.State != nil && entry.State.Initialized {
				status = provider.InitStateInitialized
			} else {
				status = provider.InitStateNotInitialized
			}
		}
		entry.Status = status
	}

	return retProviders, nil
}

func FindProvider(
	devsyConfig *config.Config,
	name string,
) (*ProviderWithOptions, error) {
	retProviders, err := LoadAllProviders(devsyConfig)
	if err != nil {
		return nil, err
	}
	if retProviders[name] == nil {
		return nil, fmt.Errorf("provider with name %s not found", name)
	}

	return retProviders[name], nil
}

func AddProvider(
	ctx context.Context,
	devsyConfig *config.Config,
	providerName, providerSourceRaw string,
) (*provider.ProviderConfig, error) {
	providerRaw, providerSource, err := ResolveInstallableProvider(ctx, providerSourceRaw)
	if err != nil {
		return nil, err
	}

	return AddProviderRaw(ctx, ProviderParams{
		DevsyConfig:  devsyConfig,
		ProviderName: providerName,
		Source:       providerSource,
		Raw:          providerRaw,
	})
}

func ResolveInstallableProvider(
	ctx context.Context,
	providerSourceRaw string,
) ([]byte, *provider.ProviderSource, error) {
	raw, source, err := resolveCompatibleProvider(ctx, providerSourceRaw)
	if err != nil {
		return nil, nil, err
	}
	if err := checkCatalogStatus(ctx, providerSourceRaw, source); err != nil {
		return nil, nil, err
	}
	return raw, source, nil
}

func AddProviderRaw(ctx context.Context, p ProviderParams) (*provider.ProviderConfig, error) {
	providerConfig, err := installRawProvider(ctx, p)
	if err != nil {
		return nil, err
	}

	err = config.UpdateConfig(p.DevsyConfig.DefaultContext, "", func(c *config.Config) error {
		if c.Current().Providers == nil {
			c.Current().Providers = map[string]*config.ProviderConfig{}
		}
		if c.Current().Providers[providerConfig.Name] == nil {
			c.Current().Providers[providerConfig.Name] = &config.ProviderConfig{
				CreationTimestamp: types.Now(),
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("save config: %w", err)
	}

	return providerConfig, nil
}

func UpdateProvider(
	ctx context.Context,
	devsyConfig *config.Config,
	providerName, providerSourceRaw string,
) (*provider.ProviderConfig, error) {
	return updateProviderFrom(ctx, ProviderParams{
		DevsyConfig:  devsyConfig,
		ProviderName: providerName,
	}, providerSourceRaw)
}

func updateProviderFrom(
	ctx context.Context,
	p ProviderParams,
	providerSourceRaw string,
) (*provider.ProviderConfig, error) {
	devsyConfig, providerName := p.DevsyConfig, p.ProviderName
	if devsyConfig.Current().Providers[providerName] == nil {
		return nil, fmt.Errorf("provider %s not found", providerName)
	}

	if providerSourceRaw == "" {
		s, err := ResolveProviderSource(devsyConfig, providerName)
		if err != nil {
			return nil, err
		}
		providerSourceRaw = s
	}

	providerRaw, providerSource, err := resolveCompatibleProvider(ctx, providerSourceRaw)
	if err != nil {
		return nil, err
	}

	p.Raw, p.Source = providerRaw, providerSource
	return updateProvider(ctx, p)
}

func CloneProvider(
	ctx context.Context,
	devsyConfig *config.Config,
	providerName, providerSourceRaw string,
) (*ProviderWithOptions, error) {
	sourceProvider, err := FindProvider(devsyConfig, providerSourceRaw)
	if err != nil {
		return nil, err
	}

	// installProvider renames the loaded config after capturing its original
	// identity, then copies its cached revision before publishing the clone.
	source := sourceProvider.Config.Source
	providerConfig, err := installProvider(
		ctx,
		ProviderParams{
			DevsyConfig:  devsyConfig,
			ProviderName: providerName,
			Source:       &source,
		},
		sourceProvider.Config)
	if err != nil {
		return nil, err
	}
	sourceProvider.Config = providerConfig
	err = config.UpdateConfig(devsyConfig.DefaultContext, "", func(c *config.Config) error {
		if c.Current().Providers == nil {
			c.Current().Providers = map[string]*config.ProviderConfig{}
		}
		c.Current().Providers[providerConfig.Name] = &config.ProviderConfig{
			CreationTimestamp: types.Now(),
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("save config: %w", err)
	}

	return sourceProvider, nil
}

func ResolveProviderSource(
	devsyConfig *config.Config,
	providerName string,
) (string, error) {
	providerConfig, err := FindProvider(devsyConfig, providerName)
	if err != nil {
		return "", fmt.Errorf("find provider: %w", err)
	}

	source := provider.GetProviderSource(providerConfig.Config.Source, providerConfig.Config.Name)
	if source == "" {
		return "", fmt.Errorf("provider %s source is missing", providerName)
	}

	return source, nil
}

func loadConfiguredProviders(
	devsyConfig *config.Config,
	retProviders map[string]*ProviderWithOptions,
) {
	defaultContext := devsyConfig.Current()
	for providerName, providerState := range defaultContext.Providers {
		if retProviders[providerName] != nil {
			retProviders[providerName].State = providerState
			continue
		}

		providerConfig, err := provider.LoadProviderConfig(
			devsyConfig.DefaultContext,
			providerName,
		)
		if err != nil {
			log.Warnf("error loading provider %s: %v", providerName, err)
			continue
		}

		retProviders[providerName] = &ProviderWithOptions{
			Config: providerConfig,
			State:  providerState,
		}
	}
}

func loadUnconfiguredProviders(
	devsyConfig *config.Config,
	retProviders map[string]*ProviderWithOptions,
) error {
	providerDir, err := provider.GetProvidersDir(devsyConfig.DefaultContext)
	if err != nil {
		return err
	}

	entries, err := os.ReadDir(providerDir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}

	for _, entry := range entries {
		if shouldSkipEntry(entry, retProviders) {
			continue
		}

		if err := loadProviderEntry(devsyConfig, entry, retProviders); err != nil {
			return err
		}
	}

	return nil
}

func shouldSkipEntry(entry os.DirEntry, retProviders map[string]*ProviderWithOptions) bool {
	return retProviders[entry.Name()] != nil || !entry.IsDir() ||
		strings.HasPrefix(entry.Name(), ".DS_Store")
}

func loadProviderEntry(
	devsyConfig *config.Config,
	entry os.DirEntry,
	retProviders map[string]*ProviderWithOptions,
) error {
	providerConfig, err := provider.LoadProviderConfig(devsyConfig.DefaultContext, entry.Name())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	retProviders[providerConfig.Name] = &ProviderWithOptions{
		Config: providerConfig,
	}

	return nil
}

func installRawProvider(ctx context.Context, p ProviderParams) (*provider.ProviderConfig, error) {
	providerConfig, err := provider.ParseAuthorProvider(bytes.NewReader(p.Raw))
	if err != nil {
		return nil, err
	}
	if err := provider.CheckCompatibility(providerConfig, runningDevsyVersion()); err != nil {
		return nil, err
	}
	return installProvider(ctx, p, providerConfig)
}

func installProvider(
	ctx context.Context,
	p ProviderParams,
	providerConfig *provider.ProviderConfig,
) (*provider.ProviderConfig, error) {
	if p.Source == nil {
		return nil, fmt.Errorf("provider source is required")
	}

	sourceName := providerConfig.Name
	providerConfig.Source = *p.Source
	if p.ProviderName != "" {
		providerConfig.Name = p.ProviderName
	}

	if err := checkProviderNotExists(p.DevsyConfig, providerConfig.Name); err != nil {
		return nil, err
	}

	providerDir, dirErr := provider.GetProviderDir(
		p.DevsyConfig.DefaultContext,
		providerConfig.Name,
	)
	if dirErr != nil {
		return nil, dirErr
	}
	saved := false
	defer removeUnsavedProviderDir(&saved, providerDir)

	// Clone has no author bytes: copy the selected immutable revision before
	// saving the renamed config, so it stays usable after deleting the source.
	if err := stageProviderIcons(ctx, p, providerConfig, sourceName); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if err := downloadAndSaveProvider(ctx, p, providerConfig); err != nil {
		return nil, err
	}
	saved = true

	return providerConfig, nil
}

// removeUnsavedProviderDir removes a provider dir that a failed install created.
func removeUnsavedProviderDir(saved *bool, providerDir string) {
	if !*saved {
		_ = os.RemoveAll(providerDir)
	}
}

// stageProviderIcons stages the icon revision the installed manifest will
// select. Clone has no author bytes, so it copies the selected immutable
// revision from sourceName instead.
func stageProviderIcons(
	ctx context.Context,
	p ProviderParams,
	providerConfig *provider.ProviderConfig,
	sourceName string,
) error {
	if len(p.Raw) > 0 {
		return prepareProviderIcons(ctx, p, providerConfig)
	}
	err := provider.CopyProviderIcons(
		ctx,
		p.DevsyConfig.DefaultContext,
		sourceName,
		providerConfig,
	)
	return handleProviderIconError(ctx, providerConfig, err)
}

func updateProvider(ctx context.Context, p ProviderParams) (*provider.ProviderConfig, error) {
	providerConfig, err := parseAndValidateProvider(p)
	if err != nil {
		return nil, err
	}

	if err := replaceProviderPrepared(ctx, p, providerConfig); err != nil {
		return nil, err
	}

	return providerConfig, nil
}

func parseAndValidateProvider(p ProviderParams) (*provider.ProviderConfig, error) {
	providerConfig, err := provider.ParseAuthorProvider(bytes.NewReader(p.Raw))
	if err != nil {
		return nil, err
	}
	if p.Source == nil {
		return nil, fmt.Errorf("provider source is required")
	}

	providerConfig.Source = *p.Source
	if p.ProviderName != "" {
		providerConfig.Name = p.ProviderName
	}
	if err := provider.CheckCompatibility(providerConfig, runningDevsyVersion()); err != nil {
		return nil, err
	}
	recordPreviousVersion(p.DevsyConfig.DefaultContext, providerConfig)
	if providerConfig.Options == nil {
		providerConfig.Options = map[string]*types.Option{}
	}

	return providerConfig, nil
}

// prepareProviderIcons stages the icon revision the installed manifest will
// select. Icons are optional, so a cache failure only drops the revision and
// the provider falls back to bundled artwork. Caller cancellation aborts the
// provider operation.
func prepareProviderIcons(
	ctx context.Context,
	p ProviderParams,
	providerConfig *provider.ProviderConfig,
) error {
	err := provider.PrepareProviderIcons(
		ctx,
		p.DevsyConfig.DefaultContext,
		providerConfig,
		p.Raw,
	)
	return handleProviderIconError(ctx, providerConfig, err)
}

func handleProviderIconError(
	ctx context.Context,
	providerConfig *provider.ProviderConfig,
	err error,
) error {
	if callerErr := ctx.Err(); callerErr != nil {
		return callerErr
	}
	if err != nil {
		providerConfig.IconRevision = ""
		log.Warnf("prepare icons for provider %s: %v", providerConfig.Name, err)
	}
	return nil
}

func checkProviderNotExists(devsyConfig *config.Config, providerName string) error {
	if devsyConfig.Current().Providers[providerName] != nil {
		return fmt.Errorf("provider %s already exists", providerName)
	}

	providerDir, err := provider.GetProviderDir(devsyConfig.DefaultContext, providerName)
	if err != nil {
		return err
	}

	if _, err := os.Stat(providerDir); err == nil {
		return fmt.Errorf("provider %s already exists", providerName)
	}

	return nil
}

func downloadAndSaveProvider(
	ctx context.Context,
	p ProviderParams,
	providerConfig *provider.ProviderConfig,
) error {
	binariesDir, err := provider.GetProviderBinariesDir(
		p.DevsyConfig.DefaultContext,
		providerConfig.Name,
	)
	if err != nil {
		return fmt.Errorf("get binaries dir: %w", err)
	}

	providerDir, err := provider.GetProviderDir(p.DevsyConfig.DefaultContext, providerConfig.Name)
	if err != nil {
		return fmt.Errorf("get provider dir: %w", err)
	}

	if _, err := provider.DownloadBinaries(
		ctx,
		providerConfig.Binaries,
		binariesDir,
	); err != nil {
		_ = os.RemoveAll(providerDir)
		return fmt.Errorf("download binaries: %w", err)
	}

	return provider.SaveProviderConfig(p.DevsyConfig.DefaultContext, providerConfig)
}

// clearInitialized marks a provider uninitialized after its source changes.
// The replacement binaries have not run their Exec.Init, so the old source's
// result says nothing about this one; leaving it set reports the provider as
// ready to loadInitializedProvider when it may not be.
func clearInitialized(devsyConfig *config.Config, providerName string) {
	if providerState := devsyConfig.Current().Providers[providerName]; providerState != nil {
		providerState.Initialized = false
	}
}

func cleanupOldOptions(
	devsyConfig *config.Config,
	providerConfig *provider.ProviderConfig,
) {
	providerState := devsyConfig.Current().Providers[providerConfig.Name]
	if providerState == nil {
		return
	}

	if providerState.RetainedSource != optionSource(providerConfig) {
		providerState.RetainedOptions = nil
		providerState.RetainedSource = ""
	}
	restoreRetainedOptions(providerState, providerConfig)
	for optionName := range providerState.Options {
		if _, ok := providerConfig.Options[optionName]; !ok {
			delete(providerState.Options, optionName)
		}
	}
}

func retainOldOptions(
	devsyConfig *config.Config,
	providerConfig *provider.ProviderConfig,
) {
	providerState := devsyConfig.Current().Providers[providerConfig.Name]
	if providerState == nil {
		return
	}

	if source := optionSource(providerConfig); providerState.RetainedSource != source {
		providerState.RetainedOptions = nil
		providerState.RetainedSource = source
	}
	for optionName, value := range providerState.Options {
		if _, ok := providerConfig.Options[optionName]; ok {
			continue
		}
		if providerState.RetainedOptions == nil {
			providerState.RetainedOptions = map[string]config.OptionValue{}
		}
		providerState.RetainedOptions[optionName] = value
	}
}

func optionSource(providerConfig *provider.ProviderConfig) string {
	source := providerConfig.Source
	return cmp.Or(source.Github, source.URL, source.File, source.Raw)
}

func restoreRetainedOptions(
	providerState *config.ProviderConfig,
	providerConfig *provider.ProviderConfig,
) {
	for optionName, value := range providerState.RetainedOptions {
		if _, ok := providerConfig.Options[optionName]; !ok {
			continue
		}
		if providerState.Options == nil {
			providerState.Options = map[string]config.OptionValue{}
		}
		if _, set := providerState.Options[optionName]; !set {
			providerState.Options[optionName] = value
		}
		delete(providerState.RetainedOptions, optionName)
	}
}

// SwitchProvider updates the provider name for the given workspace with client locking.
// It persists the new provider name before resolving the client so that FindProvider
// can locate the already-renamed provider directory.
func SwitchProvider(
	ctx context.Context,
	devsyConfig *config.Config,
	workspace *provider.Workspace,
	newProviderName string,
) error {
	oldProviderName := workspace.Provider.Name
	workspace.Provider.Name = newProviderName

	err := provider.SaveWorkspaceConfig(workspace)
	if err != nil {
		workspace.Provider.Name = oldProviderName
		return fmt.Errorf("failed to save workspace config: %w", err)
	}

	revert := func() {
		workspace.Provider.Name = oldProviderName
		_ = provider.SaveWorkspaceConfig(workspace)
	}

	client, err := Get(ctx, GetOptions{
		DevsyConfig: devsyConfig,
		Args:        []string{workspace.ID},
		Owner:       platform.AllOwnerFilter,
	})
	if err != nil {
		revert()
		return fmt.Errorf("failed to get client for workspace %s: %w", workspace.ID, err)
	}

	err = client.Lock(ctx)
	if err != nil {
		revert()
		return fmt.Errorf("failed to lock workspace %s: %w", workspace.ID, err)
	}

	defer client.Unlock()
	status, err := client.Status(ctx, client2.StatusOptions{ContainerStatus: true})
	if err != nil {
		revert()
		return fmt.Errorf("failed to get status for workspace %s: %w", workspace.ID, err)
	}

	if status != client2.StatusStopped && status != client2.StatusNotFound {
		if err := client.Stop(ctx, client2.StopOptions{}); err != nil {
			revert()
			return fmt.Errorf("failed to stop workspace %s before switching: %w", workspace.ID, err)
		}
	}

	return nil
}
