package workspace

import (
	"testing"
	"time"

	providerpkg "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var expiryNow = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

func expiringWorkspace(offset time.Duration, action string) *providerpkg.Workspace {
	expiresAt := types.NewTime(expiryNow.Add(offset))
	return &providerpkg.Workspace{ID: "ws", ExpiresAt: &expiresAt, OnExpiry: action}
}

func TestApplyExpiryDefaultsToStop(t *testing.T) {
	workspace := &providerpkg.Workspace{ID: "ws"}

	changed, err := applyExpiry(workspace, ExpiryRequest{After: time.Hour}, expiryNow)

	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, OnExpiryStop, workspace.OnExpiry)
	assert.Equal(t, expiryNow.Add(time.Hour), workspace.ExpiresAt.Time)
}

func TestApplyExpiryNewTimeDropsEarlierDelete(t *testing.T) {
	workspace := expiringWorkspace(time.Hour, OnExpiryDelete)

	_, err := applyExpiry(workspace, ExpiryRequest{After: time.Hour}, expiryNow)

	require.NoError(t, err)
	assert.Equal(t, OnExpiryStop, workspace.OnExpiry)
}

func TestApplyExpiryActionNeedsATime(t *testing.T) {
	for name, workspace := range map[string]*providerpkg.Workspace{
		"no expiry": {ID: "ws"},
		"expired":   expiringWorkspace(-time.Hour, OnExpiryStop),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := applyExpiry(workspace, ExpiryRequest{OnExpiry: OnExpiryDelete}, expiryNow)
			assert.Error(t, err)
		})
	}
}

func TestApplyExpiryStartingAnExpiredWorkspaceClearsIt(t *testing.T) {
	workspace := expiringWorkspace(-time.Hour, OnExpiryDelete)

	changed, err := applyExpiry(workspace, ExpiryRequest{}, expiryNow)

	require.NoError(t, err)
	assert.True(t, changed)
	assert.Nil(t, workspace.ExpiresAt)
	assert.Empty(t, workspace.OnExpiry)
}

func TestApplyExpiryKeepsAPendingExpiry(t *testing.T) {
	workspace := expiringWorkspace(time.Hour, OnExpiryDelete)

	changed, err := applyExpiry(workspace, ExpiryRequest{}, expiryNow)

	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, OnExpiryDelete, workspace.OnExpiry)
}

func TestExpiryRequestValidate(t *testing.T) {
	assert.NoError(t, ExpiryRequest{OnExpiry: OnExpiryDelete}.Validate())
	assert.Error(t, ExpiryRequest{OnExpiry: "destroy"}.Validate())
	assert.Error(t, ExpiryRequest{After: -time.Second}.Validate())
}

func TestExpired(t *testing.T) {
	assert.False(t, Expired(&providerpkg.Workspace{}, expiryNow))
	assert.False(t, Expired(expiringWorkspace(time.Second, ""), expiryNow))
	assert.True(t, Expired(expiringWorkspace(0, ""), expiryNow))
}
