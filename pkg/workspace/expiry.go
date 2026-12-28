package workspace

import (
	"errors"
	"fmt"
	"time"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/log"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
)

const (
	OnExpiryStop   = "stop"
	OnExpiryDelete = "delete"
)

type ExpiryRequest struct {
	After    time.Duration
	Extend   time.Duration
	OnExpiry string
}

func (r ExpiryRequest) Validate() error {
	if r.After < 0 || r.Extend < 0 {
		return fmt.Errorf("expiry must be a positive duration")
	}
	if r.After > 0 && r.Extend > 0 {
		return fmt.Errorf("set a new expiry or extend the current one, not both")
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

func ExpiryAction(workspace *providerpkg.Workspace) string {
	if workspace.OnExpiry == OnExpiryDelete && !workspace.Imported {
		return OnExpiryDelete
	}
	return OnExpiryStop
}

func (r ExpiryRequest) changes(workspace *providerpkg.Workspace, now time.Time) bool {
	return r.After > 0 || r.Extend > 0 || r.OnExpiry != "" || Expired(workspace, now)
}

func (r ExpiryRequest) actionWithoutTime() bool {
	return r.After == 0 && r.Extend == 0 && r.OnExpiry != ""
}

func deadline(now time.Time, after time.Duration) types.Time {
	exact := now.Add(after).UTC()
	rounded := exact.Truncate(time.Second)
	if rounded.Before(exact) {
		rounded = rounded.Add(time.Second)
	}
	return types.NewTime(rounded)
}

var (
	errExpiryNeedsTime  = errors.New("set an expiry time together with the expiry action")
	errNoExpiryToExtend = errors.New("the workspace has no expiry to extend")
)

func extendExpiry(
	workspace *providerpkg.Workspace,
	request ExpiryRequest,
	now time.Time,
) (bool, error) {
	if workspace.ExpiresAt == nil {
		return false, errNoExpiryToExtend
	}
	from := now
	if workspace.ExpiresAt.After(now) {
		from = workspace.ExpiresAt.Time
	}
	expiresAt := deadline(from, request.Extend)
	workspace.ExpiresAt = &expiresAt
	if request.OnExpiry != "" {
		workspace.OnExpiry = request.OnExpiry
	}
	warnExpiry(workspace)
	return true, nil
}

func applyExpiry(
	workspace *providerpkg.Workspace,
	request ExpiryRequest,
	now time.Time,
) (bool, error) {
	if request.Extend > 0 {
		return extendExpiry(workspace, request, now)
	}
	switch {
	case request.After > 0:
		expiresAt := deadline(now, request.After)
		workspace.ExpiresAt = &expiresAt
		workspace.OnExpiry = OnExpiryStop
		if request.OnExpiry != "" {
			workspace.OnExpiry = request.OnExpiry
		}
	case request.OnExpiry != "":
		if workspace.ExpiresAt == nil || Expired(workspace, now) {
			return false, errExpiryNeedsTime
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
