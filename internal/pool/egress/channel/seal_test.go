//go:build !windows

package channel

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSealedHubRefusesNewChannels(t *testing.T) {
	hub := NewHub(nil)
	t.Cleanup(func() { require.NoError(t, hub.Close()) })
	dir := shortDir(t)
	openHubChannel(t, hub, "existing", filepath.Join(dir, "existing.sock"))
	hub.Seal()
	path := filepath.Join(dir, "late.sock")
	ch, err := hub.Open("late", path, &sinkStub{})
	require.ErrorIs(t, err, errChannelStopped)
	require.Nil(t, ch)
	_, err = os.Lstat(path)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestSealPreservesExistingChannelsDuringOpenRace(t *testing.T) {
	hub, dir := NewHub(nil), shortDir(t)
	t.Cleanup(func() { require.NoError(t, hub.Close()) })
	first := openHubChannel(t, hub, "first", filepath.Join(dir, "first.sock"))
	racing := filepath.Join(dir, "racing.sock")
	acquired, release := make(chan struct{}), make(chan struct{})
	opened := make(chan error, 1)
	go func() {
		_, err := hub.Open("racing", racing, &sinkStub{}, func(*openOptions) {
			close(acquired)
			<-release
		})
		opened <- err
	}()
	<-acquired
	sealing, sealed := make(chan struct{}), make(chan struct{})
	go func() {
		close(sealing)
		hub.Seal()
		close(sealed)
	}()
	<-sealing
	close(release)
	<-sealed
	require.NoError(t, <-opened)
	hub.Seal()

	late := filepath.Join(dir, "late.sock")
	ch, err := hub.Open("late", late, &sinkStub{})
	require.ErrorIs(t, err, errChannelStopped)
	require.Nil(t, ch)
	_, err = os.Lstat(late)
	require.ErrorIs(t, err, os.ErrNotExist)

	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	defer cancel()
	for name, path := range map[string]string{"first": first.Socket(), "racing": racing} {
		sendHubReady(t, path, readyV2)
		require.NoError(t, hub.Wait(ctx, name))
	}
}
