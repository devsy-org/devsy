package devpodimport

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

const officialPrefix = "loft-sh/devpod-provider-"

var (
	devpodVariable = regexp.MustCompile(`\$\{?DEVPOD\b`)
	secretName     = regexp.MustCompile(`TOKEN$|SECRET|PASSWORD|_KEY$`)
)

type Manifest struct {
	Raw    []byte
	Config *provider.ProviderConfig
}

type ManifestResolver func(ctx context.Context, source string) (*Manifest, error)

func ResolveManifest(ctx context.Context, source string) (*Manifest, error) {
	raw, _, err := provider.ResolveProvider(ctx, source)
	if err != nil {
		return nil, err
	}
	parsed, err := provider.ParseProvider(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	return &Manifest{Raw: raw, Config: parsed}, nil
}

type providerRequest struct {
	context string
	name    string
	record  *devpodProvider
	values  map[string]config.OptionValue
}

type providerSource struct {
	value    string
	official bool
}

func (p *Planner) planProvider(ctx context.Context, request providerRequest) *Provider {
	planned := &Provider{Name: request.name, Action: ActionSkip}
	if p.Existing(request.context, request.name) {
		planned.Action, planned.Reason = ActionKeep, "already set up in Devsy"
		return planned
	}
	if provider.ProviderNameRegEx.MatchString(request.name) {
		planned.Reason = "Devsy does not accept this provider name"
		return planned
	}
	source, err := sourceOf(request.name, request.record)
	if err != nil {
		planned.Reason = err.Error()
		return planned
	}
	planned.from, planned.Source = source.value, withoutSecrets(source.value)
	manifest, err := p.Resolve(ctx, source.value)
	if err != nil {
		reason := strings.ReplaceAll(err.Error(), source.value, planned.Source)
		planned.Reason = fmt.Sprintf("cannot load %s: %s", planned.Source, reason)
		return planned
	}
	if devpodVariable.Match(manifest.Raw) {
		planned.Reason = "its commands need the DevPod program, so Devsy cannot run it"
		return planned
	}
	planned.Action = ActionAdd
	planned.Options, planned.NotCarried = providerOptions(
		request.values, manifest.Config.Options, source.official,
	)
	return planned
}

func sourceOf(name string, record *devpodProvider) (providerSource, error) {
	source := record.Source
	switch {
	case source.Internal:
		return providerSource{value: cmp.Or(source.Raw, name), official: true}, nil
	case source.Github != "":
		return githubSource(source.Github, record.Version), nil
	case source.URL != "":
		return providerSource{value: source.URL}, nil
	case source.File != "":
		return fileSource(source.File)
	}
	return providerSource{}, errors.New("DevPod did not record where it came from")
}

func githubSource(github, version string) providerSource {
	repo, _, _ := strings.Cut(github, "@")
	if short, ok := strings.CutPrefix(repo, officialPrefix); ok {
		return providerSource{value: short, official: true}
	}
	if version != "" {
		repo += "@" + version
	}
	return providerSource{value: "github.com/" + strings.TrimPrefix(repo, "github.com/")}
}

func fileSource(file string) (providerSource, error) {
	if _, err := os.Stat(file); err != nil {
		return providerSource{}, fmt.Errorf("its manifest %s is gone", file)
	}
	return providerSource{value: file}, nil
}

func withoutSecrets(source string) string {
	parsed, err := url.Parse(source)
	if err != nil || parsed.Host == "" {
		return source
	}
	parsed.User, parsed.RawQuery = nil, ""
	return parsed.String()
}

func providerOptions(
	values map[string]config.OptionValue,
	declared map[string]*types.Option,
	official bool,
) (carried, dropped []*Option) {
	for _, name := range slices.Sorted(maps.Keys(values)) {
		value := values[name]
		if !value.UserProvided || value.Value == "" {
			continue
		}
		option := newOption(name, value.Value, declared[name])
		option.Reason = dropReason(value.Value, declared[name], official)
		if option.Reason == "" {
			carried = append(carried, option)
		} else {
			dropped = append(dropped, option)
		}
	}
	return carried, dropped
}

func dropReason(value string, definition *types.Option, official bool) string {
	switch {
	case definition == nil:
		return "the Devsy provider has no such option"
	case official && strings.Contains(value, homeName):
		return "it points into DevPod's own directory"
	}
	return ""
}

func newOption(name, value string, definition *types.Option) *Option {
	option := &Option{Name: name, Value: value, raw: value}
	if secretName.MatchString(name) || definition != nil && definition.Password {
		option.Value, option.Secret = "(hidden)", true
	}
	return option
}
