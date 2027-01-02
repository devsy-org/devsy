package workspace

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/devsy-org/devsy/internal/isolation"
	"github.com/devsy-org/devsy/internal/options/resolver"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
)

var errNoMicroVMProvider = errors.New(
	"strong isolation needs a microVM provider that is ready: run " +
		"'devsy provider add microsandbox', or leave out --isolation strong",
)

var checkIsolationHost = isolation.CheckHost

func IsolationCandidates(devsyConfig *config.Config) ([]isolation.Candidate, error) {
	providers, err := LoadAllProviders(devsyConfig)
	if err != nil {
		return nil, err
	}
	var candidates []isolation.Candidate
	for _, name := range slices.Sorted(maps.Keys(providers)) {
		entry := providers[name]
		runtime, ok := isolation.Runtime(entry.Config, providerDriver(devsyConfig, entry.Config))
		if !ok {
			continue
		}
		candidates = append(candidates, isolation.Candidate{
			Provider:    name,
			Runtime:     runtime,
			Initialized: entry.State != nil && entry.State.Initialized,
		})
	}
	return candidates, nil
}

func providerDriver(devsyConfig *config.Config, cfg *providerpkg.ProviderConfig) string {
	if cfg == nil {
		return ""
	}
	options := providerpkg.ToOptions(nil, nil, devsyConfig.ProviderOptions(cfg.Name))
	return resolver.ResolveDefaultValue(cfg.Agent.Driver, options)
}

func providerForNewWorkspace(
	devsyConfig *config.Config,
	params createWorkspaceParams,
) (*ProviderWithOptions, error) {
	if params.isolation != isolation.Strong {
		return loadInitializedProvider(devsyConfig)
	}
	if !params.providerNamed {
		selected, err := selectMicroVMProvider(devsyConfig)
		if err != nil {
			return nil, err
		}
		devsyConfig.Current().DefaultProvider = selected
	}
	provider, err := loadInitializedProvider(devsyConfig)
	if err != nil {
		return nil, err
	}
	return provider, requireMicroVM(devsyConfig, provider.Config)
}

func selectMicroVMProvider(devsyConfig *config.Config) (string, error) {
	candidates, err := IsolationCandidates(devsyConfig)
	if err != nil {
		return "", err
	}
	current := devsyConfig.Current().DefaultProvider
	for _, candidate := range candidates {
		if candidate.Provider == current && candidate.Initialized {
			return current, nil
		}
	}
	picked, ok := isolation.Pick(candidates)
	if !ok {
		return "", errNoMicroVMProvider
	}
	log.Infof("strong isolation: using provider %s", picked.Provider)
	return picked.Provider, nil
}

func requireMicroVM(devsyConfig *config.Config, cfg *providerpkg.ProviderConfig) error {
	runtime, ok := isolation.Runtime(cfg, providerDriver(devsyConfig, cfg))
	if !ok {
		return fmt.Errorf(
			"provider %s does not run workspaces in a microVM, so it cannot give strong isolation",
			cfg.Name,
		)
	}
	if !isolation.RunsHere(cfg, runtime) {
		return nil
	}
	if host := checkIsolationHost(); !host.Ready {
		return fmt.Errorf("this computer cannot run microVMs: %s", host.Reason)
	}
	return nil
}

func keepIsolation(
	devsyConfig *config.Config,
	resolved resolvedWorkspace,
	workspace *providerpkg.Workspace,
	requested string,
) error {
	if resolved.created || (requested == "" && workspace.Isolation == "") {
		return nil
	}
	if err := requireMicroVM(devsyConfig, resolved.provider); err != nil {
		return fmt.Errorf("workspace %s: %w", workspace.ID, err)
	}
	if workspace.Isolation == isolation.Strong {
		return nil
	}
	workspace.Isolation = isolation.Strong
	if err := providerpkg.SaveWorkspaceConfig(workspace); err != nil {
		return fmt.Errorf("save workspace: %w", err)
	}
	return nil
}
