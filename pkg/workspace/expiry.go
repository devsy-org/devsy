package workspace

import (
	"fmt"
	"time"

	"github.com/devsy-org/devsy/pkg/log"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/types"
)

const (
	OnExpiryStop   = "stop"
	OnExpiryDelete = "delete"
)

type ExpiryRequest struct {
	After    time.Duration
	OnExpiry string
}

func (r ExpiryRequest) Validate() error {
	if r.After < 0 {
		return fmt.Errorf("expiry must be a positive duration")
	}
	switch r.OnExpiry {
	case "", OnExpiryStop, OnExpiryDelete:
		return nil
	default:
		return fmt.Errorf(
			"invalid expiry action %q: use %s or %s", r.OnExpiry, OnExpiryStop, OnExpiryDelete,
		)
	}
}

func Expired(workspace *providerpkg.Workspace, now time.Time) bool {
	return workspace.ExpiresAt != nil && !workspace.ExpiresAt.After(now)
}

func applyExpiry(
	workspace *providerpkg.Workspace,
	request ExpiryRequest,
	now time.Time,
) (bool, error) {
	switch {
	case request.After > 0:
		expiresAt := types.NewTime(now.Add(request.After).UTC().Truncate(time.Second))
		workspace.ExpiresAt = &expiresAt
		workspace.OnExpiry = OnExpiryStop
		if request.OnExpiry != "" {
			workspace.OnExpiry = request.OnExpiry
		}
	case request.OnExpiry != "":
		if workspace.ExpiresAt == nil || Expired(workspace, now) {
			return false, fmt.Errorf("set an expiry time together with the expiry action")
		}
		workspace.OnExpiry = request.OnExpiry
	case Expired(workspace, now):
		workspace.ExpiresAt = nil
		workspace.OnExpiry = ""
		log.Warnf(
			"workspace %s had expired and was started again, so its expiry was removed",
			workspace.ID,
		)
		return true, nil
	default:
		return false, nil
	}
	warnExpiry(workspace)
	return true, nil
}

func warnExpiry(workspace *providerpkg.Workspace) {
	when := workspace.ExpiresAt.Format(time.RFC3339)
	if workspace.OnExpiry == OnExpiryDelete {
		log.Warnf(
			"workspace %s will be DELETED after %s, including any work that was not pushed. "+
				"This happens when 'devsy workspace prune --expired' or the MCP server next runs",
			workspace.ID, when,
		)
		return
	}
	log.Infof(
		"workspace %s expires at %s and is stopped when 'devsy workspace prune --expired' "+
			"or the MCP server next runs",
		workspace.ID, when,
	)
}
