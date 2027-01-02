package netlimit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
)

type composeState struct {
	Project  string               `json:"project"`
	Original map[string]endpoints `json:"original"`
	Direct   []string             `json:"direct,omitempty"`
}

type composePlan struct {
	Compose
	state   *State
	members []composeMember
}

type composeMember struct {
	container
	original endpoints
	aliases  []string
	edited   bool
	cleared  bool
}

func (c Compose) plan(ctx context.Context, state *State) (composePlan, error) {
	p := composePlan{Compose: c, state: state}
	current, err := c.Containers(ctx)
	p.addMembers(current.found)
	return p, err
}

func (c Compose) Containers(ctx context.Context) (ComposeContainers, error) {
	current := ComposeContainers{project: c}
	ids, err := c.serviceIDs(ctx, "--all")
	if err != nil || len(ids) == 0 {
		return current, err
	}
	args := append([]string{"container", "inspect"}, ids...)
	raw, err := c.Docker.Run(ctx, nil, args...)
	if err != nil {
		return current, err
	}
	if err := json.Unmarshal(raw, &current.found); err != nil {
		return current, fmt.Errorf("read services of Compose project %s: %w", c.Project, err)
	}
	return current, nil
}

func (c Compose) serviceIDs(ctx context.Context, options ...string) ([]string, error) {
	args := []string{
		"ps",
		"--quiet",
		"--no-trunc",
		"--filter",
		"label=" + config.ComposeProjectLabel + "=" + c.Project,
	}
	raw, err := c.Docker.Run(ctx, nil, append(args, options...)...)
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(raw))
	slices.Sort(ids)
	return ids, nil
}

func (p *composePlan) addMembers(containers []container) {
	for _, found := range containers {
		var original endpoints
		if p.state.Compose != nil {
			original = p.state.Compose.Original[found.ID]
		}
		if found.State.Running || original != nil {
			p.members = append(p.members, composeMember{container: found, original: original})
		}
	}
}

func (p *composePlan) prepare(ctx context.Context, routes []egress.Route) error {
	if err := p.checkBindSources(ctx); err != nil {
		return err
	}
	for i := range p.members {
		m := &p.members[i]
		if err := m.check(ctx, p.Docker, routes); err != nil {
			return m.wrap(err)
		}
		if err := m.capture(p.state.Network()); err != nil {
			return m.wrap(err)
		}
	}
	return p.remember()
}

func (p *composePlan) checkBindSources(ctx context.Context) error {
	files := filesOf(p.Docker)
	writable := make(map[string]string)
	for i := range p.members {
		writableBindSources(files, writable, &p.members[i].container)
	}
	for i := range p.members {
		m := &p.members[i]
		if err := m.checkBindSources(ctx, files, writable); err != nil {
			return m.wrap(err)
		}
	}
	return nil
}

func (m *composeMember) service() string {
	return m.Config.Labels[config.ComposeServiceLabel]
}

func (m *composeMember) wrap(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf(
		"Compose service %s (%s): %w",
		m.service(),
		strings.TrimPrefix(m.Name, "/"),
		err,
	)
}

func (m *composeMember) check(ctx context.Context, d Docker, routes []egress.Route) error {
	sockets, err := filesOf(d).sockets(ctx)
	if err != nil {
		return fmt.Errorf("find this computer's container sockets: %w", err)
	}
	if err := errors.Join(m.escapes(sockets...), m.holds(routes)); err != nil {
		return err
	}
	if m.State.Running {
		return readable(ctx, d, m.ID, routes)
	}
	return nil
}

func (m *composeMember) capture(limited string) error {
	for name := range m.NetworkSettings.Networks {
		if name != limited && IsLimitNetwork(name) {
			return fmt.Errorf(
				"it already belongs to a different workspace limit on network %s",
				name,
			)
		}
	}
	if m.original == nil {
		m.original = make(endpoints, len(m.NetworkSettings.Networks))
		for name, settings := range m.NetworkSettings.Networks {
			if name != limited {
				m.original[name] = settings
			}
		}
	}
	return nil
}

func (p *composePlan) remember() error {
	state := &composeState{Project: p.Project, Original: make(map[string]endpoints, len(p.members))}
	claims := make(aliasClaims)
	for i := range p.members {
		m := &p.members[i]
		state.Original[m.ID] = m.original
		m.aliases = claims.add(m)
	}
	for _, alias := range slices.Sorted(maps.Keys(claims)) {
		if err := claims.check(alias, p.state.Sidecar()); err != nil {
			return err
		}
		if strings.IndexFunc(alias, nonDNSCharacter) == -1 {
			state.Direct = append(state.Direct, alias)
		}
	}
	p.state.Compose = state
	return nil
}

func nonDNSCharacter(r rune) bool {
	letter := r >= 'a' && r <= 'z'
	digit := r >= '0' && r <= '9'
	return !letter && !digit && r != '.' && r != '-' && r != '_'
}

type aliasClaims map[string][]aliasClaim

type aliasClaim struct {
	service  string
	networks map[string]struct{}
}

func (a aliasClaims) add(m *composeMember) []string {
	names := map[string]map[string]struct{}{}
	for network, settings := range m.original {
		for _, name := range settings.Aliases {
			alias := dnsName(name)
			if names[alias] == nil {
				names[alias] = make(map[string]struct{})
			}
			names[alias][network] = struct{}{}
		}
	}
	all := make(map[string]struct{}, len(m.original))
	for network := range m.original {
		all[network] = struct{}{}
	}
	names[dnsName(m.service())] = all
	aliases := slices.Sorted(maps.Keys(names))
	names[dnsName(strings.TrimPrefix(m.Name, "/"))] = all
	if host := dnsName(m.Config.Hostname); host != "" && !strings.HasPrefix(m.ID, host) {
		names[host] = all
	}
	for name, networks := range names {
		a[name] = append(a[name], aliasClaim{service: m.service(), networks: networks})
	}
	return aliases
}

func dnsName(value string) string {
	return strings.ToLower(strings.TrimSuffix(value, "."))
}

func (a aliasClaims) check(name, sidecar string) error {
	owners := a[name]
	switch name {
	case ProxyHost, sidecar, sidecar + nextSuffix, sidecar + oldSuffix:
		return fmt.Errorf(
			"Compose service %s uses the reserved proxy name %q",
			owners[0].service,
			name,
		)
	}
	for i, existing := range owners {
		if other := slices.IndexFunc(owners[i+1:], existing.conflicts); other >= 0 {
			return fmt.Errorf(
				"Compose alias %q belongs to services %s and %s on different networks",
				name,
				existing.service,
				owners[i+1+other].service,
			)
		}
	}
	return nil
}

func (a aliasClaim) conflicts(b aliasClaim) bool {
	return a.service != b.service && !maps.Equal(a.networks, b.networks)
}

func (p *composePlan) warnPorts() {
	ports := map[string]struct{}{}
	for i := range p.members {
		m := &p.members[i]
		if m.HostConfig.PublishAllPorts || len(m.HostConfig.PortBindings) != 0 {
			ports[m.service()] = struct{}{}
		}
	}
	if len(ports) != 0 {
		log.Warnf("published ports do not work on the internal network (Compose services: %s)",
			strings.Join(slices.Sorted(maps.Keys(ports)), ", "))
	}
}
