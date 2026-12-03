package dependency

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/devsy-org/devsy/pkg/clierr"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/dependencies"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
)

type inspectionRequest struct {
	tool         string
	home         string
	contextName  string
	providerName string
}

type savedProvider struct {
	configuration *config.Config
	manifest      *provider.ProviderConfig
}

func inspectSavedProvider(
	ctx context.Context,
	request inspectionRequest,
) (dependencies.Report, error) {
	if err := ctx.Err(); err != nil {
		return dependencies.Report{}, clierr.Classify(err)
	}
	catalog, err := dependencies.LoadCatalog()
	if err != nil {
		return dependencies.Report{}, inspectionError(
			policyBlocked,
			"cannot load the dependency catalog",
		)
	}
	saved, err := request.loadProvider()
	if err != nil {
		return dependencies.Report{}, err
	}
	if !matchingTool(catalog, saved.manifest.Source, request.tool) {
		return dependencies.Report{}, inspectionError(
			policyBlocked,
			"tool does not match a saved built-in provider dependency",
		)
	}
	return surveyReport(ctx, catalog, saved, reportMetadata())
}

func surveyReport(
	ctx context.Context,
	catalog *dependencies.Catalog,
	saved savedProvider,
	metadata dependencies.PassiveReportMetadata,
) (dependencies.Report, error) {
	result, err := workspace.SurveyProviderDependencies(
		ctx,
		workspace.ProviderDependencySurveyRequest{
			Provider: *saved.manifest,
			Target:   saved.target(),
			Host: dependencies.SurveyHost{
				GOOS:   runtime.GOOS,
				GOARCH: runtime.GOARCH,
			},
			DisableExecutableLookup: true,
		},
	)
	if err != nil || !result.ContractVerified {
		return dependencies.Report{}, inspectionFailure(
			ctx,
			"the saved provider dependency cannot be inspected passively",
		)
	}
	report, err := catalog.FormatPassiveReport(result, metadata)
	if err != nil {
		return dependencies.Report{}, inspectionFailure(
			ctx,
			"cannot format the dependency inspection report",
		)
	}
	if err := ctx.Err(); err != nil {
		return dependencies.Report{}, clierr.Classify(err)
	}
	return report, nil
}

func (request inspectionRequest) loadProvider() (savedProvider, error) {
	paths := config.NewReadOnlyPathManagerForHome(request.home)
	// This startup check does not coordinate the following reads with deletion.
	if err := config.CheckPendingContextDeletionForPassiveInspection(paths); err != nil {
		return savedProvider{}, inspectionError(
			policyBlocked,
			"cannot inspect while context deletion state is unresolved",
		)
	}
	snapshot, err := config.LoadConfigForPassiveInspection(paths, request.contextName)
	if err != nil {
		return savedProvider{}, inspectionError(
			policyBlocked,
			"cannot read saved Devsy configuration",
		)
	}
	return readSavedProvider(paths, snapshot, request.providerName)
}

func readSavedProvider(
	paths config.PathManager,
	snapshot *config.Config,
	name string,
) (savedProvider, error) {
	current := snapshot.Current()
	if name == "" {
		name = current.DefaultProvider
	}
	if name == "" || current.Providers[name] == nil {
		return savedProvider{}, inspectionError(
			policyBlocked,
			"dependency inspection requires a saved provider",
		)
	}
	if !savedName(snapshot.DefaultContext) || !savedName(name) {
		return savedProvider{}, inspectionError(
			policyBlocked,
			"the saved provider or context name is invalid",
		)
	}
	manifest, err := provider.LoadProviderConfigForPassiveInspection(
		paths,
		snapshot.DefaultContext,
		name,
	)
	if err != nil || manifest.Name != name {
		return savedProvider{}, inspectionError(
			policyBlocked,
			"cannot read the saved provider manifest",
		)
	}
	return savedProvider{configuration: snapshot, manifest: manifest}, nil
}

func savedName(name string) bool {
	return name != "." && filepath.IsLocal(name) && !strings.ContainsAny(name, `/\:`)
}

func matchingTool(
	catalog *dependencies.Catalog, source provider.ProviderSource, tool string,
) bool {
	if !source.Internal {
		return false
	}
	for _, binding := range catalog.Bindings() {
		if binding.Source.Kind != dependencies.SourceInternal ||
			binding.Source.InternalID != source.Raw {
			continue
		}
		if len(binding.Requirements) == 1 && binding.Requirements[0].ToolID == tool {
			return true
		}
	}
	return false
}

func inspectionFailure(ctx context.Context, message string) error {
	if err := ctx.Err(); err != nil {
		return clierr.Classify(err)
	}
	return inspectionError(policyBlocked, message)
}

func (saved savedProvider) target() dependencies.SurveyTarget {
	contextName := saved.configuration.DefaultContext
	providerName := saved.manifest.Name
	source := saved.manifest.Source.Raw
	// These revisions identify the public target, not the saved files or options.
	return dependencies.SurveyTarget{
		ContextName: contextName, ProviderName: providerName,
		ConfigRevision:         publicRevision("context", contextName),
		ProviderConfigRevision: publicRevision("provider", contextName, providerName, source),
	}
}

func publicRevision(fields ...string) string {
	value := "devsy.dependencies.public-target.v1\x00" + strings.Join(fields, "\x00")
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}
