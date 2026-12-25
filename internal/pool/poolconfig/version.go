package poolconfig

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
)

// policy is the part of a pool that governs what its workspaces run and can
// reach, and how long they and their credentials live. Capacity, audit
// settings and the pool name stay out, so tuning them keeps the policy version.
type policy struct {
	APIVersion  string           `json:"apiVersion"`
	Kind        string           `json:"kind"`
	Source      Source           `json:"source"`
	Provider    Provider         `json:"provider"`
	Workspace   Workspace        `json:"workspace,omitzero"`
	Lifecycle   Lifecycle        `json:"lifecycle"`
	Egress      Egress           `json:"egress"`
	Credentials []Credential     `json:"credentials,omitempty"`
	Agents      map[string]Agent `json:"agents"`
}

// PolicyVersion hashes the rules that govern a workspace. Files that differ
// only in formatting, key order, spelled-out defaults or the order of
// set-like lists share a version.
func (p *Pool) PolicyVersion() (string, error) {
	n := p.normalized()
	return hashJSON(policy{
		APIVersion:  n.APIVersion,
		Kind:        n.Kind,
		Source:      n.Spec.Source,
		Provider:    n.Spec.Provider,
		Workspace:   n.Spec.Workspace,
		Lifecycle:   n.Spec.Lifecycle,
		Egress:      n.Spec.Egress,
		Credentials: n.Spec.Credentials,
		Agents:      n.Spec.Agents,
	})
}

// ConfigVersion hashes the whole normalized pool, so a change that leaves the
// policy version alone, such as a new audit directory, is still visible.
func (p *Pool) ConfigVersion() (string, error) {
	n := p.normalized()
	return hashJSON(&n)
}

func hashJSON(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode pool config: %w", err)
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// normalized copies the pool with ports, delivery targets, repositories and
// agent credentials sorted and deduplicated, with repository names lowercased.
// Validation already refuses duplicates; this keeps the hash stable if a
// caller skips it. Command arguments and allow rules keep their order.
func (p *Pool) normalized() Pool {
	n := *p
	n.Spec.Workspace.Limits = canonicalLimits(p.Spec.Workspace.Limits)
	n.Spec.Egress.Allow = normalizedAllow(p.Spec.Egress.Allow)
	n.Spec.Credentials = normalizedCredentials(p.Spec.Credentials)
	n.Spec.Agents = normalizedAgents(p.Spec.Agents)
	return n
}

func canonicalLimits(w WorkspaceLimits) WorkspaceLimits {
	if limits, err := LimitsFrom(w); err == nil {
		return limits.canonicalSettings()
	}
	return w
}

func normalizedAllow(rules []AllowRule) []AllowRule {
	out := slices.Clone(rules)
	for i := range out {
		out[i].Ports = sortedSet(out[i].Ports)
		out[i].CIDR = canonicalCIDR(out[i].CIDR)
	}
	return out
}

func canonicalCIDR(cidr string) string {
	if prefix, err := netip.ParsePrefix(cidr); err == nil {
		return prefix.String()
	}
	return cidr
}

func normalizedCredentials(credentials []Credential) []Credential {
	out := slices.Clone(credentials)
	for i := range out {
		out[i].Deliver = sortedSet(out[i].Deliver)
		out[i].GitHubApp = normalizedGitHubApp(out[i].GitHubApp)
	}
	return out
}

func normalizedGitHubApp(app *GitHubApp) *GitHubApp {
	if app == nil || app.Scope == nil {
		return app
	}
	copied, scope := *app, *app.Scope
	scope.Repositories = sortedSet(lowered(scope.Repositories))
	copied.Scope = &scope
	return &copied
}

func normalizedAgents(agents map[string]Agent) map[string]Agent {
	if agents == nil {
		return nil
	}
	out := maps.Clone(agents)
	for name, agent := range out {
		agent.Credentials = sortedSet(agent.Credentials)
		out[name] = agent
	}
	return out
}

// lowered matches validation, which treats repository names as case-insensitive.
func lowered(items []string) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = strings.ToLower(item)
	}
	return out
}

func sortedSet[T cmp.Ordered](items []T) []T {
	out := slices.Clone(items)
	slices.Sort(out)
	return slices.Compact(out)
}
