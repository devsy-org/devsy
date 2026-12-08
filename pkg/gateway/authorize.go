package gateway

import (
	"errors"

	"golang.org/x/crypto/ssh"
)

// DenyReason says why a connection or key query was refused. It is for logs
// and tests only; clients always see the same generic failure.
type DenyReason string

// Reasons a decision can be denied.
const (
	DenyGatewayDisabled   DenyReason = "gateway-disabled"
	DenyBadUser           DenyReason = "bad-user"
	DenyUnknownGrant      DenyReason = "unknown-grant"
	DenyGrantRevoked      DenyReason = "grant-revoked"
	DenyGrantDisabled     DenyReason = "grant-disabled"
	DenyWorkspaceDisabled DenyReason = "workspace-disabled"
	DenyKeyMismatch       DenyReason = "key-mismatch"
	DenyStale             DenyReason = "stale-generation"
)

// DenyError is the error form of a DenyReason.
type DenyError struct{ Reason DenyReason }

func (e *DenyError) Error() string { return "access denied: " + string(e.Reason) }

// IsDenied reports whether err is a policy denial.
func IsDenied(err error) bool {
	_, ok := errors.AsType[*DenyError](err)

	return ok
}

// Decision pins the policy state a connection was admitted under.
type Decision struct {
	Grant                Grant
	WorkspaceGeneration  uint64
	GrantGeneration      uint64
	AuthenticatedKeyHash string
}

// Authorize checks a proposed key for a grant ID. It starts no backend work
// and an empty key list never means open access: with no matching grant the
// answer is always a denial.
func (p *Policy) Authorize(grantID string, key ssh.PublicKey) (Decision, error) {
	d, err := p.admit(grantID)
	if err != nil {
		return Decision{}, err
	}
	stored, err := ParseStoredKey(d.Grant.PublicKey, d.Grant.Fingerprint)
	if err != nil || key == nil || !KeysEqual(stored, key) {
		return Decision{}, &DenyError{Reason: DenyKeyMismatch}
	}
	d.AuthenticatedKeyHash = d.Grant.Fingerprint

	return d, nil
}

// admit applies every switch except the key comparison.
func (p *Policy) admit(grantID string) (Decision, error) {
	if !p.Gateway.Enabled {
		return Decision{}, &DenyError{Reason: DenyGatewayDisabled}
	}
	if !ValidGrantID(grantID) {
		return Decision{}, &DenyError{Reason: DenyBadUser}
	}
	g, ok := p.FindGrant(grantID)
	if !ok {
		return Decision{}, &DenyError{Reason: DenyUnknownGrant}
	}
	if err := checkGrantState(g); err != nil {
		return Decision{}, err
	}
	w, ok := p.FindWorkspace(g.Context, g.WorkspaceUID)
	if !ok || !w.Enabled {
		return Decision{}, &DenyError{Reason: DenyWorkspaceDisabled}
	}

	return Decision{
		Grant:               g,
		WorkspaceGeneration: w.Generation,
		GrantGeneration:     g.Generation,
	}, nil
}

func checkGrantState(g Grant) error {
	if g.Revoked {
		return &DenyError{Reason: DenyGrantRevoked}
	}
	if !g.Enabled {
		return &DenyError{Reason: DenyGrantDisabled}
	}

	return nil
}

// Recheck confirms a pinned decision still holds. It fails when the gateway
// was disabled or the workspace or grant was disabled, revoked or changed
// since admission. Other gateway settings, such as the listen address or the
// advertised host, do not end a session that is still authorized.
func (p *Policy) Recheck(d Decision) error {
	cur, err := p.admit(d.Grant.ID)
	if err != nil {
		return err
	}
	if cur.GrantGeneration != d.GrantGeneration ||
		cur.WorkspaceGeneration != d.WorkspaceGeneration {
		return &DenyError{Reason: DenyStale}
	}

	return nil
}
