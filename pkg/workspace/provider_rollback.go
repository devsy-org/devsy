package workspace

import (
	"context"
	"fmt"
	"strings"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

func installedRef(providerConfig *provider.ProviderConfig) string {
	if providerConfig.Source.ResolvedRef != "" {
		return providerConfig.Source.ResolvedRef
	}
	return providerConfig.Version
}

func releaseRef(providerConfig *provider.ProviderConfig) string {
	if providerConfig.Source.ResolvedRef != "" {
		return providerConfig.Source.ResolvedRef
	}
	_, tag := provider.SplitSourceAndTag(providerConfig.Source.Raw)
	return tag
}

func recordPreviousVersion(contextName string, replacement *provider.ProviderConfig) {
	if replacement.Source.Github == "" {
		return
	}
	installed, err := provider.LoadProviderConfig(contextName, replacement.Name)
	if err != nil || installed == nil ||
		!strings.EqualFold(installed.Source.Github, replacement.Source.Github) {
		return
	}
	previous := releaseRef(installed)
	if previous == "" || previous == releaseRef(replacement) {
		replacement.Source.PreviousRef = installed.Source.PreviousRef
		return
	}
	replacement.Source.PreviousRef = previous
}

func RollbackProvider(
	ctx context.Context,
	devsyConfig *config.Config,
	providerName string,
) (from, to string, err error) {
	found, err := FindProvider(devsyConfig, providerName)
	if err != nil {
		return "", "", err
	}
	to = found.Config.Source.PreviousRef
	if to == "" {
		return "", "", fmt.Errorf(
			"no earlier version of provider %s is recorded; "+
				"pick one from 'devsy provider versions %s' and "+
				"run 'devsy provider set-source %s --version <tag>'",
			providerName, providerName, providerName,
		)
	}
	from = installedRef(found.Config)
	if err := SetProviderVersion(ctx, devsyConfig, providerName, to); err != nil {
		return "", "", err
	}
	return from, to, nil
}
