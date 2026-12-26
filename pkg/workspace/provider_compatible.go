package workspace

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

type compatibleResolver struct {
	resolve      func(ctx context.Context, source string) ([]byte, *provider.ProviderSource, error)
	listVersions func(source string) ([]provider.ProviderVersion, error)
	devsyVersion func() string
}

func defaultCompatibleResolver() compatibleResolver {
	return compatibleResolver{
		resolve: provider.ResolveProvider,
		listVersions: func(source string) ([]provider.ProviderVersion, error) {
			versions, err := provider.ListVersionsForSource(source, provider.ListVersionsOptions{})
			if err != nil {
				return nil, err
			}
			return provider.MarkCompatibility(
				versions,
				catalogRequirement(source),
				runningDevsyVersion(),
			), nil
		},
		devsyVersion: runningDevsyVersion,
	}
}

func resolveCompatibleProvider(
	ctx context.Context,
	providerSourceRaw string,
) ([]byte, *provider.ProviderSource, error) {
	return defaultCompatibleResolver().run(ctx, providerSourceRaw)
}

func (r compatibleResolver) run(
	ctx context.Context,
	providerSourceRaw string,
) ([]byte, *provider.ProviderSource, error) {
	raw, source, err := r.resolve(ctx, providerSourceRaw)
	if err != nil {
		return nil, nil, err
	}
	incompatible := r.incompatibility(raw)
	if incompatible == nil || !followsLatestRelease(providerSourceRaw, source) {
		return raw, source, nil
	}

	olderRaw, olderSource, tag := r.newestCompatible(ctx, source)
	if olderSource == nil {
		return raw, source, nil
	}
	olderSource.Raw = providerSourceRaw
	log.Warnf(
		"%s Installing %s, the newest version that works with this Devsy.",
		incompatible.Message, tag,
	)
	return olderRaw, olderSource, nil
}

func (r compatibleResolver) incompatibility(raw []byte) *clierr.CLIError {
	providerConfig, parseErr := provider.ParseAuthorProvider(bytes.NewReader(raw))
	if parseErr != nil {
		providerConfig = nil
	}
	var cliErr *clierr.CLIError
	err := provider.CheckCompatibility(providerConfig, r.devsyVersion())
	if errors.As(err, &cliErr) && cliErr.Code == clierr.CodeProviderIncompatible {
		return cliErr
	}
	return nil
}

func (r compatibleResolver) newestCompatible(
	ctx context.Context,
	latest *provider.ProviderSource,
) (raw []byte, source *provider.ProviderSource, tag string) {
	base := "github.com/" + strings.TrimPrefix(latest.Github, "github.com/")
	versions, err := r.listVersions(base)
	if err != nil {
		log.Debugf("list versions of %s: %v", base, err)
		return nil, nil, ""
	}

	for _, candidate := range versions {
		if ctx.Err() != nil {
			break
		}
		if candidate.Incompatible() || candidate.Tag == latest.ResolvedRef {
			continue
		}
		candidateRaw, candidateSource, err := r.resolve(ctx, base+"@"+candidate.Tag)
		if err != nil {
			log.Debugf("resolve %s@%s: %v", base, candidate.Tag, err)
			continue
		}
		if r.installable(candidateRaw) {
			return candidateRaw, candidateSource, candidate.Tag
		}
	}
	return nil, nil, ""
}

func (r compatibleResolver) installable(raw []byte) bool {
	if _, err := provider.ParseAuthorProvider(bytes.NewReader(raw)); err != nil {
		log.Debugf("skip a release with an invalid provider.yaml: %v", err)
		return false
	}
	return r.incompatibility(raw) == nil
}

func followsLatestRelease(providerSourceRaw string, source *provider.ProviderSource) bool {
	if source == nil || source.Github == "" || source.Internal {
		return false
	}
	return !strings.Contains(providerSourceRaw, "@")
}
