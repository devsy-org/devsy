package agent

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testIdleStop(t *testing.T) IdleStop {
	t.Helper()
	dir := t.TempDir()
	return IdleStop{
		PolicyPath:   filepath.Join(dir, "data", "idle-stop.json"),
		ActivityPath: filepath.Join(dir, "activity"),
		WatcherPath:  filepath.Join(dir, "watcher"),
		Interval:     time.Millisecond,
		MinTimeout:   time.Minute,
	}
}

func TestIdleStopExpiresOnlyWithAPolicyAndNoActivity(t *testing.T) {
	idle := testIdleStop(t)
	started := time.Now()
	later := started.Add(time.Hour)

	expired, err := idle.expired(started, later)
	require.NoError(t, err)
	assert.False(t, expired, "no policy")

	require.NoError(t, idle.SetPolicy("10m"))
	expired, err = idle.expired(started, started.Add(9*time.Minute))
	require.NoError(t, err)
	assert.False(t, expired)
	expired, err = idle.expired(started, later)
	require.NoError(t, err)
	assert.True(t, expired)

	require.NoError(t, TouchActivity(idle.ActivityPath, later.Add(-time.Minute)))
	expired, err = idle.expired(started, later)
	require.NoError(t, err)
	assert.False(t, expired, "recent activity")

	require.NoError(t, idle.SetPolicy(""))
	require.NoError(t, idle.SetPolicy(""))
	expired, err = idle.expired(started, later.Add(time.Hour))
	require.NoError(t, err)
	assert.False(t, expired, "cleared policy")
}

func TestIdleStopCountsFromDaemonStartAndHonorsTheMinimum(t *testing.T) {
	idle := testIdleStop(t)
	require.NoError(t, idle.SetPolicy("1s"))
	started := time.Now().Add(time.Hour)

	expired, err := idle.expired(started, started.Add(30*time.Second))
	require.NoError(t, err)
	assert.False(t, expired)
	expired, err = idle.expired(started, started.Add(time.Minute))
	require.NoError(t, err)
	assert.True(t, expired)
}

func TestIdleStopAllowsABootGraceUntilActivity(t *testing.T) {
	idle := testIdleStop(t)
	idle.BootGrace = 5 * time.Minute
	require.NoError(t, idle.SetPolicy("1m"))
	started := time.Now().Add(time.Hour)

	expired, err := idle.expired(started, started.Add(4*time.Minute))
	require.NoError(t, err)
	assert.False(t, expired, "nothing has connected since the restart")
	expired, err = idle.expired(started, started.Add(5*time.Minute))
	require.NoError(t, err)
	assert.True(t, expired)

	require.NoError(t, TouchActivity(idle.ActivityPath, started.Add(time.Second)))
	expired, err = idle.expired(started, started.Add(time.Second+time.Minute))
	require.NoError(t, err)
	assert.True(t, expired)
}

func TestIdleStopWatch(t *testing.T) {
	idle := testIdleStop(t)
	idle.MinTimeout = 20 * time.Millisecond
	assert.False(t, idle.Watching())
	require.NoError(t, idle.SetPolicy("20ms"))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	require.ErrorIs(t, idle.Watch(ctx), ErrInactivityExpired)
	assert.True(t, idle.Watching())
}
