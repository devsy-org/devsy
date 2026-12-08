package gateway

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestRevokeHooksDoNothingWithoutAGateway(t *testing.T) {
	home, err := os.MkdirTemp("", "gh")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv(config.EnvHome, home)
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)

	require.NoError(t, RevokeForWorkspace(context.Background(), testContext, testUID1))
	require.NoError(t, RevokeForContext(context.Background(), testContext))
	require.NoDirExists(t, filepath.Join(home, "gateway"), "deleting a workspace leaves no trace")
}

func TestRevokeHooksRevokeByUIDAndContext(t *testing.T) {
	home, err := os.MkdirTemp("", "gh")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv(config.EnvHome, home)
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	store, err := OpenDefault()
	require.NoError(t, err)
	ctl := &Controller{Store: store}
	for _, uid := range []string{testUID1, testUID2} {
		spec, _ := testSpec(t, uid)
		_, err := ctl.Mutate(context.Background(), Mutation{Kind: MutAddGrant, Grant: &spec})
		require.NoError(t, err)
	}
	other, _ := testSpec(t, "uid-3")
	other.Context = testOtherCtx
	_, err = ctl.Mutate(context.Background(), Mutation{Kind: MutAddGrant, Grant: &other})
	require.NoError(t, err)

	require.NoError(t, RevokeForWorkspace(context.Background(), testContext, testUID1))
	p, err := store.Load()
	require.NoError(t, err)
	live := map[string]bool{}
	for _, g := range p.Grants {
		live[g.WorkspaceUID] = !g.Revoked
	}
	require.Equal(t, map[string]bool{testUID1: false, testUID2: true, "uid-3": true}, live)

	require.NoError(t, RevokeForContext(context.Background(), testContext))
	p, err = store.Load()
	require.NoError(t, err)
	for _, g := range p.Grants {
		require.Equal(t, g.Context == testOtherCtx, !g.Revoked, g.WorkspaceUID)
	}
}

const testUIDUnknown = "uid-unknown"

type uidResolver map[string]error

func (r uidResolver) Lookup(_ context.Context, _, uid string) (WorkspaceInfo, error) {
	return WorkspaceInfo{}, r[uid]
}

func TestRevokeGoneForContextRevokesOnlyUIDsThatAreGone(t *testing.T) {
	home, err := os.MkdirTemp("", "gh")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv(config.EnvHome, home)
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	store, err := OpenDefault()
	require.NoError(t, err)
	ctl := &Controller{Store: store}
	// The stored names are all stale or unrelated: none is matched by name.
	for i, uid := range []string{testUID1, testUID2, testUIDUnknown} {
		spec, _ := testSpec(t, uid)
		spec.WorkspaceID = fmt.Sprintf("%s-%d", testWorkspaceIDA, i)
		_, err := ctl.Mutate(context.Background(), Mutation{Kind: MutAddGrant, Grant: &spec})
		require.NoError(t, err)
	}
	resolver := uidResolver{
		testUID1:       ErrWorkspaceGone,
		testUID2:       nil, // still exists, now under another name
		testUIDUnknown: errors.New("lookup failed"),
	}

	require.NoError(t, RevokeGoneForContext(context.Background(), resolver, testContext))

	p, err := store.Load()
	require.NoError(t, err)
	live := map[string]bool{}
	for _, g := range p.Grants {
		live[g.WorkspaceUID] = !g.Revoked
	}
	require.Equal(t, map[string]bool{testUID1: false, testUID2: true, testUIDUnknown: true}, live)
}
