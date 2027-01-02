package workspaceaddress

import (
	"cmp"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/devsy-org/devsy/internal/desktop"
	"github.com/devsy-org/devsy/internal/ide/codeserver"
	"github.com/devsy-org/devsy/internal/ide/openvscode"
	devcontainer "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

const localhost = "localhost"

type Target struct {
	Host string
	Port int
}

func (t Target) Address() string { return net.JoinHostPort(t.Host, strconv.Itoa(t.Port)) }

type namedTarget struct {
	name   string
	target Target
}

type PortConfig struct {
	forwarded []Target
	labelled  []namedTarget
	rules     *devcontainer.PortRules
	local     map[int]devcontainer.PortAttribute
}

func SavedPorts(record Record) PortConfig {
	result, err := provider.LoadWorkspaceResult(record.Context, record.Workspace)
	if err != nil || result == nil {
		return NewPortConfig(nil)
	}
	return NewPortConfig(result.MergedConfig)
}

func NewPortConfig(merged *devcontainer.MergedDevContainerConfig) PortConfig {
	if merged == nil {
		return PortConfig{rules: devcontainer.NewPortRules(nil, nil)}
	}
	ports := PortConfig{
		rules: devcontainer.NewPortRules(merged.PortsAttributes, merged.OtherPortsAttributes),
		local: map[int]devcontainer.PortAttribute{},
	}
	for _, entry := range merged.ForwardPorts {
		if target, ok := parseTarget(entry); ok {
			ports.forwarded = append(ports.forwarded, target)
		}
	}
	for key, attribute := range merged.PortsAttributes {
		if target, ok := parseTarget(key); ok {
			addPort(&ports, target, attribute)
		}
	}
	slices.SortFunc(ports.labelled, func(a, b namedTarget) int {
		return cmp.Or(
			cmp.Compare(a.target.Port, b.target.Port),
			cmp.Compare(a.target.Host, b.target.Host),
		)
	})
	return ports
}

func addPort(p *PortConfig, target Target, attribute devcontainer.PortAttribute) {
	if target.Host == localhost {
		p.local[target.Port] = attribute
	}
	if name := hostLabel(attribute.Label); name != "" {
		p.labelled = append(p.labelled, namedTarget{name: name, target: target})
	}
}

func parseTarget(value string) (Target, bool) {
	host, number, found := strings.Cut(value, ":")
	if !found {
		host, number = localhost, value
	}
	port, err := strconv.Atoi(number)
	if err != nil || port < 1 || port > 65535 || host == "" {
		return Target{}, false
	}
	return Target{Host: host, Port: port}, true
}

func hostLabel(label string) string {
	name := strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, strings.ToLower(label)), "-")
	if _, err := strconv.Atoi(name); err == nil || !dnsLabel.MatchString(name) {
		return ""
	}
	return name
}

func (p PortConfig) Named(selector string) (Target, bool) {
	if port, err := strconv.Atoi(selector); err == nil {
		return parseTarget(strconv.Itoa(port))
	}
	for _, entry := range p.names() {
		if entry.name == selector {
			return entry.target, true
		}
	}
	if selector == desktop.AddressName {
		return Target{Host: localhost, Port: desktop.Port}, true
	}
	return Target{}, false
}

func (p PortConfig) Declared() (Target, bool) {
	if len(p.forwarded) == 0 {
		return Target{}, false
	}
	return p.forwarded[0], true
}

func (p PortConfig) Detected(listening []int) (Target, bool) {
	candidates := p.Applications(listening)
	if labelled := slices.IndexFunc(candidates, p.isLabelled); labelled >= 0 {
		return Target{Host: localhost, Port: candidates[labelled]}, true
	}
	if len(candidates) != 1 {
		return Target{}, false
	}
	return Target{Host: localhost, Port: candidates[0]}, true
}

func (p PortConfig) Applications(listening []int) []int {
	return slices.DeleteFunc(slices.Clone(listening), func(port int) bool {
		attribute := p.attribute(port)
		return port == openvscode.DefaultVSCodePort ||
			port == codeserver.DefaultCodeServerPort ||
			!attribute.ShouldAutoForward()
	})
}

func (p PortConfig) attribute(port int) devcontainer.PortAttribute {
	if attribute, ok := p.rules.Number(port); ok {
		return attribute
	}
	if attribute, ok := p.local[port]; ok {
		return attribute
	}
	return p.rules.FromPattern("")
}

func (p PortConfig) isLabelled(port int) bool {
	attribute, _ := p.rules.Number(port)
	local := Target{Host: localhost, Port: port}
	return attribute.Label != "" || slices.ContainsFunc(p.labelled, func(entry namedTarget) bool {
		return entry.target == local
	})
}

func (p PortConfig) names() []namedTarget {
	candidates := slices.Clone(p.labelled)
	for _, target := range p.forwarded {
		if target.Host != localhost {
			name := hostLabel(target.Host)
			candidates = append(candidates, namedTarget{name: name, target: target})
		}
	}
	seen := map[string]bool{"": true}
	return slices.DeleteFunc(candidates, func(entry namedTarget) bool {
		duplicate := seen[entry.name]
		seen[entry.name] = true
		return duplicate
	})
}
