//go:build windows

package gateway

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestCheckOwnerRejectsForeignAccount(t *testing.T) {
	foreign, err := windows.StringToSid("S-1-5-21-111-222-333-9999")
	require.NoError(t, err)
	require.ErrorIs(t, checkOwner(foreign), errForeignOwner)
	require.ErrorIs(t, checkOwner(nil), errForeignOwner)

	sid, err := OwnerSID()
	require.NoError(t, err)
	own, err := windows.StringToSid(sid)
	require.NoError(t, err)
	require.NoError(t, checkOwner(own))
}

func TestRestrictToOwnerAcceptsOwnPaths(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, requireOwnedByUser(dir))
	require.NoError(t, restrictToOwner(dir, true))
}

func TestDialControlReachesPipeOwnedByCurrentUser(t *testing.T) {
	store := shortStore(t)
	ln, err := store.listenControl()
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			_ = conn.Close()
		}
	}()

	conn, err := store.dialControl(context.Background())
	require.NoError(t, err, "a pipe owned by this user is reachable")
	_ = conn.Close()
}
