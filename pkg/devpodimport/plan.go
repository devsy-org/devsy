package devpodimport

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/devsy-org/devsy/pkg/config"
)

const (
	ActionAdd    = "add"
	ActionKeep   = "keep"
	ActionSkip   = "skip"
	ActionFailed = "failed"
)

type Plan struct {
	DevPodHome string     `json:"devpodHome"`
	Applied    bool       `json:"applied"`
	Contexts   []*Context `json:"contexts"`
}

type Context struct {
	Name            string       `json:"name"`
	Action          string       `json:"action"`
	Reason          string       `json:"reason,omitempty"`
	DefaultProvider string       `json:"defaultProvider,omitempty"`
	Options         []*Option    `json:"options,omitempty"`
	Providers       []*Provider  `json:"providers,omitempty"`
	Workspaces      []*Workspace `json:"workspaces,omitempty"`
	Warnings        []string     `json:"warnings,omitempty"`
}

type Option struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Secret bool   `json:"secret,omitempty"`
	Reason string `json:"reason,omitempty"`
	raw    string
}

func (o *Option) Raw() string { return o.raw }

type Provider struct {
	Name       string    `json:"name"`
	Action     string    `json:"action"`
	Source     string    `json:"source,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	Options    []*Option `json:"options,omitempty"`
	NotCarried []*Option `json:"notCarried,omitempty"`
	from       string
}

func (p *Provider) From() string { return p.from }

type Planner struct {
	Devsy    *config.Config
	Resolve  ManifestResolver
	Existing func(contextName, providerName string) bool
}

func (p *Planner) Plan(ctx context.Context, home string) (*Plan, error) {
	source, err := load(home)
	if err != nil {
		return nil, err
	}
	plan := &Plan{DevPodHome: home}
	for _, name := range source.contextNames() {
		planned, err := p.planContext(ctx, source, name)
		if err != nil {
			return nil, err
		}
		plan.Contexts = append(plan.Contexts, planned)
	}
	return plan, nil
}

func (p *Planner) planContext(
	ctx context.Context,
	source *installation,
	name string,
) (*Context, error) {
	planned := &Context{Name: name, Action: ActionKeep}
	if reason := invalidContextName(name); reason != "" {
		planned.Action, planned.Reason = ActionSkip, reason
		return planned, nil
	}
	target := p.Devsy.Contexts[name]
	if target == nil {
		planned.Action, target = ActionAdd, &config.ContextConfig{}
	}
	devpod := source.config.Contexts[name]
	if devpod == nil {
		devpod = &config.ContextConfig{}
	}
	planned.Options = contextOptions(devpod.Options, target.Options)
	if err := p.planProviders(ctx, source, planned); err != nil {
		return nil, err
	}
	if target.DefaultProvider == "" && planned.adds(devpod.DefaultProvider) {
		planned.DefaultProvider = devpod.DefaultProvider
	}
	return planned, planWorkspaces(source, planned)
}

func invalidContextName(name string) string {
	if err := config.ValidateContextName(name); err != nil {
		return err.Error()
	}
	return ""
}

func (c *Context) adds(providerName string) bool {
	return slices.ContainsFunc(c.Providers, func(p *Provider) bool {
		return p.Name == providerName && p.Action == ActionAdd
	})
}

func contextOptions(from, to map[string]config.OptionValue) []*Option {
	var options []*Option
	for _, name := range slices.Sorted(maps.Keys(from)) {
		value := from[name].Value
		if to[name].Value == "" && transferable(name, value) {
			options = append(options, &Option{Name: name, Value: value, raw: value})
		}
	}
	return options
}

func transferable(name, value string) bool {
	if value == "" || name == config.ContextOptionAgentURL {
		return false
	}
	return slices.ContainsFunc(config.ContextOptions, func(option config.ContextOption) bool {
		return option.Name == name && (len(option.Enum) == 0 || slices.Contains(option.Enum, value))
	})
}

func (p *Planner) planProviders(ctx context.Context, source *installation, planned *Context) error {
	read, err := readRecords[devpodProvider](
		source.home, planned.Name, "providers", "provider.json",
	)
	if err != nil {
		return err
	}
	for _, problem := range read.unreadable {
		planned.Warnings = append(planned.Warnings, fmt.Sprintf("unreadable provider %s", problem))
	}
	devpod := source.config.Contexts[planned.Name]
	for _, name := range slices.Sorted(maps.Keys(read.found)) {
		var values map[string]config.OptionValue
		if devpod != nil {
			values = devpod.ProviderOptions(name)
		}
		planned.Providers = append(planned.Providers, p.planProvider(ctx, providerRequest{
			context: planned.Name,
			name:    name,
			record:  read.found[name],
			values:  values,
		}))
	}
	return nil
}
