// Package gateway implements the remote access gateway: one host-side SSH
// listener that routes authorized public keys to existing local workspaces.
//
// This is connection access control. It does not isolate guests from each
// other or from anything their container account can already reach.
package gateway

import (
	"errors"
	"fmt"
	"time"
)

const (
	// SchemaVersion is the only policy file version this package reads.
	SchemaVersion = 1

	// DefaultListenAddress keeps a new gateway reachable from this host only.
	DefaultListenAddress = "127.0.0.1:22022"

	// MaxGrants bounds the grants and workspace records in one policy file.
	MaxGrants = 128

	// MaxPolicyBytes bounds the policy file read from disk.
	MaxPolicyBytes = 1 << 20

	minPort      = 1024
	maxPort      = 65535
	reservedPort = 2222

	maxLabelLen = 64
	grantPrefix = "g-"
)

// Policy is the versioned, persisted gateway state.
type Policy struct {
	SchemaVersion int               `json:"schemaVersion"`
	Gateway       Settings          `json:"gateway"`
	Workspaces    []WorkspaceAccess `json:"workspaces"`
	Grants        []Grant           `json:"grants"`
}

// Settings is the single listener configuration. Generation counts every
// accepted policy change and is what workers acknowledge.
type Settings struct {
	ID             string `json:"gatewayId"`
	Enabled        bool   `json:"enabled"`
	ListenAddress  string `json:"listenAddress"`
	AdvertisedHost string `json:"advertisedHost,omitempty"`
	Generation     uint64 `json:"generation"`
}

// WorkspaceAccess is the access switch of one workspace, independent of the
// revocation state of its grants.
type WorkspaceAccess struct {
	Context      string `json:"context"`
	WorkspaceUID string `json:"workspaceUid"`
	Enabled      bool   `json:"enabled"`
	Generation   uint64 `json:"generation"`
}

// Grant binds one client public key to one workspace and one container user.
// The ID is a routing name, not a secret.
type Grant struct {
	ID           string    `json:"id"`
	Label        string    `json:"label"`
	Context      string    `json:"context"`
	WorkspaceUID string    `json:"workspaceUid"`
	WorkspaceID  string    `json:"workspaceId,omitempty"`
	RunAsUser    string    `json:"runAsUser"`
	UID          int       `json:"uid"`
	GID          int       `json:"gid"`
	PublicKey    string    `json:"publicKey"`
	Fingerprint  string    `json:"fingerprint"`
	Enabled      bool      `json:"enabled"`
	Revoked      bool      `json:"revoked,omitempty"`
	Generation   uint64    `json:"generation"`
	CreatedAt    time.Time `json:"createdAt"`
}

// Identity is the verified container account a grant runs as.
type Identity struct {
	User string `json:"user"`
	UID  int    `json:"uid"`
	GID  int    `json:"gid"`
}

// GrantSpec is the input to AddGrant.
type GrantSpec struct {
	Label        string   `json:"label"`
	Context      string   `json:"context"`
	WorkspaceUID string   `json:"workspaceUid"`
	WorkspaceID  string   `json:"workspaceId,omitempty"`
	Identity     Identity `json:"identity"`
	PublicKey    string   `json:"publicKey"`
}

// Errors returned by policy mutations.
var (
	ErrUnsupportedSchema = errors.New("unsupported gateway policy schema version")
	ErrGrantNotFound     = errors.New("grant not found")
	ErrGrantLimit        = fmt.Errorf("gateway policy is limited to %d grants", MaxGrants)
	ErrWorkspaceLimit    = fmt.Errorf("gateway policy is limited to %d workspaces", MaxGrants)
	ErrDuplicateGrant    = errors.New("an active grant for this key, workspace and user exists")
)

// NewPolicy returns a disabled policy with a fresh gateway ID.
func NewPolicy() (*Policy, error) {
	id, err := randomHex(16)
	if err != nil {
		return nil, err
	}

	return &Policy{
		SchemaVersion: SchemaVersion,
		Gateway: Settings{
			ID:            id,
			ListenAddress: DefaultListenAddress,
			Generation:    1,
		},
		Workspaces: []WorkspaceAccess{},
		Grants:     []Grant{},
	}, nil
}

// Clone returns a deep copy.
func (p *Policy) Clone() *Policy {
	out := *p
	out.Workspaces = append([]WorkspaceAccess{}, p.Workspaces...)
	out.Grants = append([]Grant{}, p.Grants...)

	return &out
}

// FindGrant returns the grant with the given ID.
func (p *Policy) FindGrant(id string) (Grant, bool) {
	for _, g := range p.Grants {
		if g.ID == id {
			return g, true
		}
	}

	return Grant{}, false
}

// FindWorkspace returns the access record of a workspace.
func (p *Policy) FindWorkspace(contextName, uid string) (WorkspaceAccess, bool) {
	for _, w := range p.Workspaces {
		if w.Context == contextName && w.WorkspaceUID == uid {
			return w, true
		}
	}

	return WorkspaceAccess{}, false
}
