package gateway

import (
	"time"
)

// bump advances the policy generation and returns the new value.
func (p *Policy) bump() uint64 {
	p.Gateway.Generation++

	return p.Gateway.Generation
}

// SetEnabled turns the whole gateway on or off. Grants are kept.
func (p *Policy) SetEnabled(enabled bool) bool {
	if p.Gateway.Enabled == enabled {
		return false
	}
	p.Gateway.Enabled = enabled
	p.bump()

	return true
}

// Configure sets the listener endpoint and the advertised host. An empty
// argument leaves that field unchanged.
func (p *Policy) Configure(listen, advertise string) error {
	next := p.Gateway
	if listen != "" {
		next.ListenAddress = listen
	}
	if advertise != "" {
		next.AdvertisedHost = advertise
	}
	if err := next.validate(); err != nil {
		return err
	}
	if next == p.Gateway {
		return nil
	}
	p.Gateway = next
	p.bump()

	return nil
}

// SetWorkspaceEnabled flips a workspace access record, creating it when
// missing. New records start disabled, so only enabling creates one.
func (p *Policy) SetWorkspaceEnabled(contextName, uid string, enabled bool) bool {
	i := p.workspaceIndex(contextName, uid)
	if i < 0 {
		if !enabled {
			return false
		}
		p.Workspaces = append(p.Workspaces, WorkspaceAccess{
			Context: contextName, WorkspaceUID: uid, Enabled: true, Generation: p.bump(),
		})

		return true
	}
	if p.Workspaces[i].Enabled == enabled {
		return false
	}
	p.Workspaces[i].Enabled = enabled
	p.Workspaces[i].Generation = p.bump()

	return true
}

func (p *Policy) workspaceIndex(contextName, uid string) int {
	for i, w := range p.Workspaces {
		if w.Context == contextName && w.WorkspaceUID == uid {
			return i
		}
	}

	return -1
}

// AddGrant authorizes one key for one workspace and account. The workspace
// access record is created disabled when it does not exist.
func (p *Policy) AddGrant(spec GrantSpec, now time.Time) (Grant, error) {
	key, err := ParsePublicKey(spec.PublicKey)
	if err != nil {
		return Grant{}, err
	}
	g, err := p.newGrant(spec, key)
	if err != nil {
		return Grant{}, err
	}
	g.CreatedAt = now.UTC().Truncate(time.Second)
	if err := g.validate(); err != nil {
		return Grant{}, err
	}
	if err := p.makeRoom(); err != nil {
		return Grant{}, err
	}
	if err := p.ensureWorkspace(g.Context, g.WorkspaceUID); err != nil {
		return Grant{}, err
	}
	p.Grants = append(p.Grants, g)

	return g, nil
}

func (p *Policy) newGrant(spec GrantSpec, key ParsedKey) (Grant, error) {
	if p.hasActiveGrant(spec, key.Fingerprint) {
		return Grant{}, ErrDuplicateGrant
	}
	id, err := NewGrantID()
	if err != nil {
		return Grant{}, err
	}

	return Grant{
		ID:           id,
		Label:        spec.Label,
		Context:      spec.Context,
		WorkspaceUID: spec.WorkspaceUID,
		WorkspaceID:  spec.WorkspaceID,
		RunAsUser:    spec.Identity.User,
		UID:          spec.Identity.UID,
		GID:          spec.Identity.GID,
		PublicKey:    key.Line,
		Fingerprint:  key.Fingerprint,
		Enabled:      true,
		Generation:   p.bump(),
	}, nil
}

func (p *Policy) hasActiveGrant(spec GrantSpec, fingerprint string) bool {
	for _, g := range p.Grants {
		if !g.Revoked && g.Fingerprint == fingerprint && g.Context == spec.Context &&
			g.WorkspaceUID == spec.WorkspaceUID && g.RunAsUser == spec.Identity.User {
			return true
		}
	}

	return false
}

// makeRoom drops the oldest revoked records when the file is full. Grant IDs
// are random, so a dropped record can never be resurrected by name.
func (p *Policy) makeRoom() error {
	for len(p.Grants) >= MaxGrants {
		i := p.oldestRevoked()
		if i < 0 {
			return ErrGrantLimit
		}
		p.Grants = append(p.Grants[:i], p.Grants[i+1:]...)
	}

	return nil
}

func (p *Policy) oldestRevoked() int {
	found := -1
	for i, g := range p.Grants {
		if g.Revoked && (found < 0 || g.CreatedAt.Before(p.Grants[found].CreatedAt)) {
			found = i
		}
	}

	return found
}

func (p *Policy) ensureWorkspace(contextName, uid string) error {
	if p.workspaceIndex(contextName, uid) >= 0 {
		return nil
	}
	if len(p.Workspaces) >= MaxGrants {
		p.pruneIdleWorkspaces()
	}
	if len(p.Workspaces) >= MaxGrants {
		return ErrWorkspaceLimit
	}
	p.Workspaces = append(p.Workspaces, WorkspaceAccess{
		Context: contextName, WorkspaceUID: uid, Generation: p.bump(),
	})

	return nil
}

// pruneIdleWorkspaces drops disabled records that no live grant refers to.
func (p *Policy) pruneIdleWorkspaces() {
	kept := p.Workspaces[:0]
	for _, w := range p.Workspaces {
		if w.Enabled || p.hasLiveGrant(w) {
			kept = append(kept, w)
		}
	}
	p.Workspaces = kept
}

func (p *Policy) hasLiveGrant(w WorkspaceAccess) bool {
	for _, g := range p.Grants {
		if !g.Revoked && g.Context == w.Context && g.WorkspaceUID == w.WorkspaceUID {
			return true
		}
	}

	return false
}

// RevokeGrant permanently disables one grant. The record stays as a marker so
// the same ID is never valid again.
func (p *Policy) RevokeGrant(id string) (Grant, error) {
	for i, g := range p.Grants {
		if g.ID != id {
			continue
		}
		if !g.Revoked {
			p.Grants[i].Revoked = true
			p.Grants[i].Enabled = false
			p.Grants[i].Generation = p.bump()
		}

		return p.Grants[i], nil
	}

	return Grant{}, ErrGrantNotFound
}

// RevokeWorkspace revokes every grant of a workspace and removes its access
// record. It returns how many grants were newly revoked.
func (p *Policy) RevokeWorkspace(contextName, uid string) int {
	return p.revokeWhere(func(g Grant) bool {
		return g.Context == contextName && g.WorkspaceUID == uid
	})
}

// CleanupUIDs lists the UIDs of the workspaces in the context that still hold
// something to clean up: an unrevoked grant, or a workspace access record. The
// access record stays after every grant of a workspace is revoked, so it is a
// candidate on its own. UIDs come in order of first appearance, grants first.
// The workspace ID cached in a grant goes stale when a workspace is renamed
// while the gateway is stopped, so a caller must confirm each UID against the
// workspace records before it revokes one.
func (p *Policy) CleanupUIDs(contextName string) []string {
	var uids []string
	seen := map[string]bool{}
	add := func(uid string) {
		if !seen[uid] {
			seen[uid] = true
			uids = append(uids, uid)
		}
	}
	for _, g := range p.Grants {
		if g.Context == contextName && !g.Revoked {
			add(g.WorkspaceUID)
		}
	}
	for _, w := range p.Workspaces {
		if w.Context == contextName {
			add(w.WorkspaceUID)
		}
	}

	return uids
}

// RevokeContext revokes every grant of a context.
func (p *Policy) RevokeContext(contextName string) int {
	return p.revokeWhere(func(g Grant) bool { return g.Context == contextName })
}

func (p *Policy) revokeWhere(match func(Grant) bool) int {
	count := 0
	for i, g := range p.Grants {
		if !match(g) || g.Revoked {
			continue
		}
		p.Grants[i].Revoked = true
		p.Grants[i].Enabled = false
		p.Grants[i].Generation = p.bump()
		count++
	}
	p.dropWorkspaces(match)

	return count
}

// dropWorkspaces removes access records selected by match, which sees only
// the context and workspace UID of each record.
func (p *Policy) dropWorkspaces(match func(Grant) bool) {
	kept := p.Workspaces[:0]
	for _, w := range p.Workspaces {
		if !match(Grant{Context: w.Context, WorkspaceUID: w.WorkspaceUID}) {
			kept = append(kept, w)
		}
	}
	if len(kept) != len(p.Workspaces) {
		p.bump()
	}
	p.Workspaces = kept
}

// SetDisplayID refreshes the cached workspace ID after a rename. It never
// changes authorization, so it does not advance any grant generation.
func (p *Policy) SetDisplayID(contextName, uid, id string) bool {
	changed := false
	for i, g := range p.Grants {
		if g.Context == contextName && g.WorkspaceUID == uid && g.WorkspaceID != id {
			p.Grants[i].WorkspaceID = id
			changed = true
		}
	}

	return changed
}
