package mcp

import (
	"context"
	"fmt"
	"sort"

	"github.com/devsy-org/devsy/cmd/flags"
	cmdprovider "github.com/devsy-org/devsy/cmd/provider"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type providerSummary struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Default bool   `json:"default,omitempty"`
	Status  string `json:"status,omitempty"`
}

type providerListOutput struct {
	Providers []providerSummary `json:"providers"`
}

type providerAddInput struct {
	Source  string            `json:"source"            jsonschema:"required"`
	Name    string            `json:"name,omitempty"`
	Options map[string]string `json:"options,omitempty"`
	Use     bool              `json:"use,omitempty"`
}

type providerNameInput struct {
	Name string `json:"name" jsonschema:"required"`
}

type providerProfilesInput struct {
	Name string `json:"name,omitempty"`
}

type providerProfilesOutput struct {
	Provider string                         `json:"provider"`
	Profiles []provider.NamedMachineProfile `json:"profiles"`
}

func handleProviderProfiles(g *flags.GlobalFlags, name string) (providerProfilesOutput, error) {
	devsyConfig, err := config.LoadConfig(g.Context, g.Provider)
	if err != nil {
		return providerProfilesOutput{}, err
	}
	if name == "" {
		name = devsyConfig.Current().DefaultProvider
	}
	if err := requireField("name", name); err != nil {
		return providerProfilesOutput{}, err
	}
	found, err := workspace.FindProvider(devsyConfig, name)
	if err != nil {
		return providerProfilesOutput{}, err
	}
	profiles, err := provider.ListMachineProfiles(devsyConfig.DefaultContext, found.Config)
	if err != nil {
		return providerProfilesOutput{}, err
	}
	return providerProfilesOutput{Provider: found.Config.Name, Profiles: profiles}, nil
}

func registerProviderProfilesTool(s *sdkmcp.Server, g *flags.GlobalFlags) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "provider_profiles",
		Annotations: readOnlyTool(),
		Description: "List the named machine sizes of a provider (the default provider " +
			"when 'name' is omitted). A profile's name is what workspace_create " +
			"accepts as 'machine_profile'.",
	}, safeHandler(func(
		_ context.Context, _ *sdkmcp.CallToolRequest, in providerProfilesInput,
	) (*sdkmcp.CallToolResult, any, error) {
		out, err := handleProviderProfiles(g, in.Name)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return nil, out, nil
	}))
}

func registerProviderTools(s *sdkmcp.Server, g *flags.GlobalFlags) {
	registerProviderProfilesTool(s, g)

	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "provider_list",
		Annotations: readOnlyTool(),
		Description: "List configured Devsy providers. The 'name' field of each " +
			"entry is what workspace_create accepts as its 'provider' argument; " +
			"the 'default' field marks which one is used when 'provider' is omitted.",
	}, safeHandler(func(ctx context.Context, _ *sdkmcp.CallToolRequest, _ struct{},
	) (*sdkmcp.CallToolResult, providerListOutput, error) {
		out, err := handleProviderList(ctx, g)
		if err != nil {
			return errorResult(err), providerListOutput{}, nil
		}
		return nil, out, nil
	}))

	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "provider_add",
		Annotations: changingTool(true),
		Description: "Add a provider from a source: a short registry name " +
			"(e.g. 'docker', 'kubernetes'), a GitHub release URL, or a local path " +
			"to a provider config file. Call provider_list afterward to confirm.",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in providerAddInput,
	) (*sdkmcp.CallToolResult, opOK, error) {
		if err := requireField("source", in.Source); err != nil {
			return errorResult(err), opOK{}, nil
		}
		return opResultHandler(func() error { return runProviderAdd(ctx, g, in) })
	}))

	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "provider_delete",
		Annotations: changingTool(true),
		Description: "Delete a configured provider by name (must match provider_list).",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in providerNameInput,
	) (*sdkmcp.CallToolResult, opOK, error) {
		if err := requireField("name", in.Name); err != nil {
			return errorResult(err), opOK{}, nil
		}
		return opResultHandler(func() error { return runProviderDelete(ctx, g, in.Name) })
	}))

	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "provider_use",
		Annotations: changingTool(true),
		Description: "Set a provider as the default for new workspaces. The name " +
			"must match provider_list. After this, workspace_create calls without " +
			"an explicit 'provider' use this provider.",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in providerNameInput,
	) (*sdkmcp.CallToolResult, opOK, error) {
		if err := requireField("name", in.Name); err != nil {
			return errorResult(err), opOK{}, nil
		}
		return opResultHandler(func() error { return runProviderUse(ctx, g, in.Name) })
	}))
}

func handleProviderList(_ context.Context, g *flags.GlobalFlags) (providerListOutput, error) {
	devsyConfig, err := config.LoadConfig(g.Context, g.Provider)
	if err != nil {
		return providerListOutput{}, err
	}

	providers, err := workspace.LoadAllProviders(devsyConfig)
	if err != nil {
		return providerListOutput{}, err
	}

	defaultProvider := devsyConfig.Current().DefaultProvider

	summaries := make([]providerSummary, 0, len(providers))
	for _, entry := range providers {
		summaries = append(summaries, providerSummary{
			Name:    entry.Config.Name,
			Version: entry.Config.Version,
			Default: entry.Config.Name == defaultProvider,
			Status:  string(entry.Status),
		})
	}
	sort.Slice(summaries, func(i, j int) bool {
		return summaries[i].Name < summaries[j].Name
	})

	return providerListOutput{Providers: summaries}, nil
}

func runProviderAdd(ctx context.Context, g *flags.GlobalFlags, in providerAddInput) error {
	args := []string{}
	if in.Name != "" {
		args = append(args, fmt.Sprintf("--name=%s", in.Name))
	}
	args = append(args, fmt.Sprintf("--use=%t", in.Use))
	for k, v := range in.Options {
		// Use --flag=value single-token form so a key starting with "-" cannot
		// be reparsed by pflag as a separate flag.
		args = append(args, fmt.Sprintf("--option=%s=%s", k, v))
	}
	args = append(args, "--")
	args = append(args, in.Source)

	cobraCmd := cmdprovider.NewAddCmd(g)
	cobraCmd.SetArgs(args)
	cobraCmd.SetContext(ctx)
	return cobraCmd.Execute()
}

func runProviderDelete(ctx context.Context, g *flags.GlobalFlags, name string) error {
	devsyConfig, err := config.LoadConfig(g.Context, g.Provider)
	if err != nil {
		return err
	}

	unlock, err := provider.LockProvider(devsyConfig.DefaultContext, name)
	if err != nil {
		return err
	}
	defer unlock()

	devsyConfig, err = config.LoadConfig(devsyConfig.DefaultContext, g.Provider)
	if err != nil {
		return err
	}
	return cmdprovider.DeleteProvider(ctx, devsyConfig, name, cmdprovider.DeleteOptions{})
}

func runProviderUse(_ context.Context, g *flags.GlobalFlags, name string) error {
	return cmdprovider.UseProvider(g.Context, g.Provider, name)
}
