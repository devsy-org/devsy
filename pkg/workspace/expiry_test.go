package workspace

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
	"github.com/gofrs/flock"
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

func TestApplyExpiryNeverRoundsTheDeadlineDown(t *testing.T) {
	workspace := &providerpkg.Workspace{ID: "ws"}
	now := expiryNow.Add(900 * time.Millisecond)

	_, err := applyExpiry(workspace, ExpiryRequest{After: 50 * time.Millisecond}, now)

	require.NoError(t, err)
	assert.False(t, Expired(workspace, now))
}

func TestNewWorkspaceRequestIsCheckedBeforeProvisioning(t *testing.T) {
	cloud := &providerpkg.ProviderConfig{Name: "cloud"}

	err := checkNewWorkspaceRequest(cloud, createWorkspaceParams{
		expiry: &ExpiryRequest{OnExpiry: OnExpiryDelete},
	})

	assert.ErrorIs(t, err, errExpiryNeedsTime)
	assert.NoError(t, checkNewWorkspaceRequest(cloud, createWorkspaceParams{
		expiry: &ExpiryRequest{After: time.Hour, OnExpiry: OnExpiryDelete},
	}))
}

func TestDeadlineDoesNotOverflow(t *testing.T) {
	longest := time.Duration(math.MaxInt64)

	assert.True(t, deadline(expiryNow, longest).After(expiryNow))
}

func TestWriteExpiryKeepsTheCommittedWorkspace(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	committed := &providerpkg.Workspace{
		ID: "ws", UID: "one", Context: config.DefaultContext, DevContainerImage: "newer",
	}
	require.NoError(t, providerpkg.SaveWorkspaceConfig(committed))
	stale := providerpkg.CloneWorkspace(committed)
	stale.DevContainerImage = "older"

	_, err := writeExpiry(context.Background(), stale, ExpiryRequest{After: time.Hour})
	require.NoError(t, err)

	saved, err := providerpkg.LoadWorkspaceConfig(config.DefaultContext, "ws")
	require.NoError(t, err)
	assert.Equal(t, "newer", saved.DevContainerImage)
	assert.NotNil(t, saved.ExpiresAt)

	stale.UID = "two"
	_, err = writeExpiry(context.Background(), stale, ExpiryRequest{After: time.Hour})
	assert.ErrorContains(t, err, "was replaced")
}

func TestAnExpiryThatPassedDuringAStartIsRemoved(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	workspace := expiringWorkspace(-time.Minute, OnExpiryDelete)
	workspace.UID, workspace.Context = "one", config.DefaultContext
	require.NoError(t, providerpkg.SaveWorkspaceConfig(workspace))

	removed, err := removePassedExpiry(context.Background(), workspace, expiryNow)
	require.NoError(t, err)
	require.True(t, removed)

	saved, err := providerpkg.LoadWorkspaceConfig(config.DefaultContext, "ws")
	require.NoError(t, err)
	assert.Nil(t, saved.ExpiresAt)
	assert.Empty(t, saved.OnExpiry)
	assert.False(t, Expired(saved, expiryNow))
}

func TestAnExpiryStillAheadSurvivesAStart(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	workspace := expiringWorkspace(time.Hour, OnExpiryDelete)
	workspace.UID, workspace.Context = "one", config.DefaultContext
	require.NoError(t, providerpkg.SaveWorkspaceConfig(workspace))

	removed, err := removePassedExpiry(context.Background(), workspace, expiryNow)
	require.NoError(t, err)
	assert.False(t, removed)

	saved, err := providerpkg.LoadWorkspaceConfig(config.DefaultContext, "ws")
	require.NoError(t, err)
	require.NotNil(t, saved.ExpiresAt)
	assert.Equal(t, OnExpiryDelete, saved.OnExpiry)
}

func TestStartInProgressFollowsTheWorkspaceLock(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	workspace := &providerpkg.Workspace{ID: "ws", UID: "one", Context: config.DefaultContext}
	require.NoError(t, providerpkg.SaveWorkspaceConfig(workspace))
	assert.False(t, StartInProgress(config.DefaultContext, "ws"))

	unlock, err := lockWorkspaceLifecycle(context.Background(), workspace)
	require.NoError(t, err)
	path, err := clientimplementation.WorkspaceLockPath(config.DefaultContext, "ws")
	require.NoError(t, err)
	held, err := flock.New(path).TryLock()
	require.NoError(t, err)
	require.False(t, held)
	assert.True(t, StartInProgress(config.DefaultContext, "ws"))

	unlock()
	assert.False(t, StartInProgress(config.DefaultContext, "ws"))
}

func TestApplyExpiryExtendAddsToThePendingTime(t *testing.T) {
	pending := deadline(expiryNow, time.Hour)
	workspace := &providerpkg.Workspace{ExpiresAt: &pending, OnExpiry: OnExpiryDelete}

	changed, err := applyExpiry(workspace, ExpiryRequest{Extend: 24 * time.Hour}, expiryNow)

	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, deadline(expiryNow, 25*time.Hour), *workspace.ExpiresAt)
	assert.Equal(t, OnExpiryDelete, workspace.OnExpiry)
}

func TestApplyExpiryExtendStartsFromNowAfterExpiry(t *testing.T) {
	past := deadline(expiryNow, -time.Hour)
	workspace := &providerpkg.Workspace{ExpiresAt: &past, OnExpiry: OnExpiryStop}

	_, err := applyExpiry(workspace, ExpiryRequest{Extend: time.Hour}, expiryNow)

	require.NoError(t, err)
	assert.Equal(t, deadline(expiryNow, time.Hour), *workspace.ExpiresAt)
}

func TestApplyExpiryExtendNeedsAnExpiry(t *testing.T) {
	workspace := &providerpkg.Workspace{}

	_, err := applyExpiry(workspace, ExpiryRequest{Extend: time.Hour}, expiryNow)

	require.ErrorIs(t, err, errNoExpiryToExtend)
	assert.Nil(t, workspace.ExpiresAt)
}
