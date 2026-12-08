package gateway

import (
	"errors"
	"fmt"
	"time"
)

// MutationKind names one typed policy change.
type MutationKind string

// Mutation kinds. The CLI, the worker control transport and a future desktop
// adapter all go through these, so every change takes the same path.
const (
	MutSetEnabled      MutationKind = "set-enabled"
	MutConfigure       MutationKind = "configure"
	MutSetWorkspace    MutationKind = "set-workspace-enabled"
	MutAddGrant        MutationKind = "add-grant"
	MutRevokeGrant     MutationKind = "revoke-grant"
	MutRevokeWorkspace MutationKind = "revoke-workspace"
	MutRevokeContext   MutationKind = "revoke-context"
	MutRevokeID        MutationKind = "revoke-workspace-id"
	MutSetDisplayID    MutationKind = "set-display-id"
)

// Mutation is one requested policy change.
type Mutation struct {
	Kind         MutationKind `json:"kind"`
	Enabled      bool         `json:"enabled,omitempty"`
	Listen       string       `json:"listen,omitempty"`
	Advertise    string       `json:"advertise,omitempty"`
	Context      string       `json:"context,omitempty"`
	WorkspaceUID string       `json:"workspaceUid,omitempty"`
	WorkspaceID  string       `json:"workspaceId,omitempty"`
	GrantID      string       `json:"grantId,omitempty"`
	Grant        *GrantSpec   `json:"grant,omitempty"`
}

// MutationResult carries what a mutation produced.
type MutationResult struct {
	Grant   *Grant `json:"grant,omitempty"`
	Revoked int    `json:"revoked,omitempty"`
}

type mutationFunc func(m Mutation, p *Policy, now time.Time) (MutationResult, bool, error)

var mutations = map[MutationKind]mutationFunc{
	MutSetEnabled:      applySetEnabled,
	MutConfigure:       applyConfigure,
	MutSetWorkspace:    applySetWorkspace,
	MutAddGrant:        applyAddGrant,
	MutRevokeGrant:     applyRevokeGrant,
	MutRevokeWorkspace: applyRevokeWorkspace,
	MutRevokeContext:   applyRevokeContext,
	MutRevokeID:        applyRevokeWorkspaceID,
	MutSetDisplayID:    applySetDisplayID,
}

// Apply runs the mutation against p. It reports whether p changed.
func (m Mutation) Apply(p *Policy, now time.Time) (MutationResult, bool, error) {
	fn, ok := mutations[m.Kind]
	if !ok {
		return MutationResult{}, false, fmt.Errorf("unknown mutation %q", m.Kind)
	}

	return fn(m, p, now)
}

func applySetEnabled(m Mutation, p *Policy, _ time.Time) (MutationResult, bool, error) {
	return MutationResult{}, p.SetEnabled(m.Enabled), nil
}

func applyConfigure(m Mutation, p *Policy, _ time.Time) (MutationResult, bool, error) {
	before := p.Gateway.Generation
	if err := p.Configure(m.Listen, m.Advertise); err != nil {
		return MutationResult{}, false, err
	}

	return MutationResult{}, p.Gateway.Generation != before, nil
}

func applySetWorkspace(m Mutation, p *Policy, _ time.Time) (MutationResult, bool, error) {
	if err := validateRef(m.Context, m.WorkspaceUID); err != nil {
		return MutationResult{}, false, err
	}

	return MutationResult{}, p.SetWorkspaceEnabled(m.Context, m.WorkspaceUID, m.Enabled), nil
}

func applyAddGrant(m Mutation, p *Policy, now time.Time) (MutationResult, bool, error) {
	if m.Grant == nil {
		return MutationResult{}, false, errors.New("grant is required")
	}
	g, err := p.AddGrant(*m.Grant, now)
	if err != nil {
		return MutationResult{}, false, err
	}

	return MutationResult{Grant: &g}, true, nil
}

func applyRevokeGrant(m Mutation, p *Policy, _ time.Time) (MutationResult, bool, error) {
	before, ok := p.FindGrant(m.GrantID)
	if !ok {
		return MutationResult{}, false, ErrGrantNotFound
	}
	g, err := p.RevokeGrant(m.GrantID)
	if err != nil {
		return MutationResult{}, false, err
	}

	return MutationResult{Grant: &g, Revoked: 1}, !before.Revoked, nil
}

func applyRevokeWorkspace(m Mutation, p *Policy, _ time.Time) (MutationResult, bool, error) {
	if err := validateRef(m.Context, m.WorkspaceUID); err != nil {
		return MutationResult{}, false, err
	}
	before := p.Gateway.Generation
	n := p.RevokeWorkspace(m.Context, m.WorkspaceUID)

	return MutationResult{Revoked: n}, p.Gateway.Generation != before, nil
}

func applyRevokeWorkspaceID(m Mutation, p *Policy, _ time.Time) (MutationResult, bool, error) {
	if err := validateContextName(m.Context); err != nil {
		return MutationResult{}, false, err
	}
	if m.WorkspaceID == "" {
		return MutationResult{}, false, errors.New("workspace id is required")
	}
	before := p.Gateway.Generation
	n := p.RevokeWorkspaceID(m.Context, m.WorkspaceID)

	return MutationResult{Revoked: n}, p.Gateway.Generation != before, nil
}

func applyRevokeContext(m Mutation, p *Policy, _ time.Time) (MutationResult, bool, error) {
	if err := validateContextName(m.Context); err != nil {
		return MutationResult{}, false, err
	}
	before := p.Gateway.Generation
	n := p.RevokeContext(m.Context)

	return MutationResult{Revoked: n}, p.Gateway.Generation != before, nil
}

func applySetDisplayID(m Mutation, p *Policy, _ time.Time) (MutationResult, bool, error) {
	if err := validateRef(m.Context, m.WorkspaceUID); err != nil {
		return MutationResult{}, false, err
	}

	return MutationResult{}, p.SetDisplayID(m.Context, m.WorkspaceUID, m.WorkspaceID), nil
}

func validateRef(contextName, uid string) error {
	if err := validateContextName(contextName); err != nil {
		return err
	}

	return validateUID(uid)
}
