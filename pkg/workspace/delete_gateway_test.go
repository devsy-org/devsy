package workspace

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

const (
	gatewayTestLabel = "laptop"
	gatewayTestUser  = "dev"
)

func testGatewayKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	sshPub, err := ssh.NewPublicKey(pub)
	require.NoError(t, err)

	return string(ssh.MarshalAuthorizedKey(sshPub))
}

// A forced delete of a workspace whose client cannot load removes the folder
// without a client. The grant must still be revoked, or importing the export
// (which keeps the UID) before the worker restarts would restore access.
func TestForceDeleteFolderRevokesGatewayGrants(t *testing.T) {
	isolateByUIDHome(t)
	const uid = "uid-forced"
	saveWorkspace(t, &providerpkg.Workspace{
		ID: brokenWorkspaceID, UID: uid, Context: testDefaultContext,
	})
	store, err := gateway.OpenDefault()
	require.NoError(t, err)
	ctl := &gateway.Controller{Store: store}
	spec := gateway.GrantSpec{
		Label:        gatewayTestLabel,
		Context:      testDefaultContext,
		WorkspaceUID: uid,
		WorkspaceID:  brokenWorkspaceID,
		Identity:     gateway.Identity{User: gatewayTestUser, UID: 1000, GID: 1000},
		PublicKey:    testGatewayKey(t),
	}
	out, err := ctl.Mutate(context.Background(), gateway.Mutation{
		Kind: gateway.MutAddGrant, Grant: &spec,
	})
	require.NoError(t, err)
	grantID := out.Result.Grant.ID

	id, err := forceDeleteFolder(
		context.Background(),
		DeleteOptions{
			DevsyConfig: &config.Config{DefaultContext: testDefaultContext},
			quiescer:    testQuiescer(func(context.Context, string) error { return nil }),
		},
		brokenWorkspaceID,
	)

	require.NoError(t, err)
	require.Equal(t, brokenWorkspaceID, id)
	p, err := store.Load()
	require.NoError(t, err)
	g, ok := p.FindGrant(grantID)
	require.True(t, ok)
	require.True(t, g.Revoked, "the forced-folder path must revoke like the client path")
}

const (
	importedWorkspaceID = "imported"
	brokenWorkspaceID   = "broken"
	partialWorkspaceID  = "partial"
)

// Deleting an imported workspace only unlinks the local folder. The import
// keeps the exported UID, so the grants must be revoked here too, or a
// re-import of the same export matches them again.
func TestDeleteImportedWorkspaceRevokesGatewayGrants(t *testing.T) {
	isolateByUIDHome(t)
	const uid = "uid-imported"
	saveWorkspace(t, &providerpkg.Workspace{
		ID: importedWorkspaceID, UID: uid, Context: testDefaultContext, Imported: true,
	})
	store, err := gateway.OpenDefault()
	require.NoError(t, err)
	ctl := &gateway.Controller{Store: store}
	spec := gateway.GrantSpec{
		Label:        gatewayTestLabel,
		Context:      testDefaultContext,
		WorkspaceUID: uid,
		WorkspaceID:  importedWorkspaceID,
		Identity:     gateway.Identity{User: gatewayTestUser, UID: 1000, GID: 1000},
		PublicKey:    testGatewayKey(t),
	}
	out, err := ctl.Mutate(context.Background(), gateway.Mutation{
		Kind: gateway.MutAddGrant, Grant: &spec,
	})
	require.NoError(t, err)
	grantID := out.Result.Grant.ID

	fake := &preResolvedDeleteClient{
		workspaceID: importedWorkspaceID,
		config: &providerpkg.Workspace{
			ID: importedWorkspaceID, UID: uid, Context: testDefaultContext, Imported: true,
		},
	}
	id, err := Delete(context.Background(), DeleteOptions{
		DevsyConfig: &config.Config{DefaultContext: testDefaultContext},
		Client:      fake,
		quiescer:    testQuiescer(func(context.Context, string) error { return nil }),
	})

	require.NoError(t, err)
	require.Equal(t, importedWorkspaceID, id)
	require.False(t, fake.deleted, "an imported delete never reaches the remote client")
	p, err := store.Load()
	require.NoError(t, err)
	g, ok := p.FindGrant(grantID)
	require.True(t, ok)
	require.True(t, g.Revoked, "the imported-workspace path must revoke by UID")
}

func addTestGrant(t *testing.T, uid, workspaceID string) (*gateway.Store, string) {
	t.Helper()
	store, err := gateway.OpenDefault()
	require.NoError(t, err)
	spec := gateway.GrantSpec{
		Label:        gatewayTestLabel,
		Context:      testDefaultContext,
		WorkspaceUID: uid,
		WorkspaceID:  workspaceID,
		Identity:     gateway.Identity{User: gatewayTestUser, UID: 1000, GID: 1000},
		PublicKey:    testGatewayKey(t),
	}
	out, err := (&gateway.Controller{Store: store}).Mutate(context.Background(), gateway.Mutation{
		Kind: gateway.MutAddGrant, Grant: &spec,
	})
	require.NoError(t, err)

	return store, out.Result.Grant.ID
}

func requireGrantRevoked(t *testing.T, store *gateway.Store, grantID string, want bool) {
	t.Helper()
	p, err := store.Load()
	require.NoError(t, err)
	g, ok := p.FindGrant(grantID)
	require.True(t, ok)
	require.Equal(t, want, g.Revoked)
}

// An unreadable record leaves no UID, but the grants carry the workspace ID.
func TestForceDeleteFolderRevokesByIDWhenRecordIsUnreadable(t *testing.T) {
	isolateByUIDHome(t)
	const uid = "uid-corrupt"
	saveWorkspace(
		t,
		&providerpkg.Workspace{ID: brokenWorkspaceID, UID: uid, Context: testDefaultContext},
	)
	store, grantID := addTestGrant(t, uid, brokenWorkspaceID)
	dir, err := providerpkg.GetWorkspaceDir(testDefaultContext, brokenWorkspaceID)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, providerpkg.WorkspaceConfigFile), []byte("{not json"), 0o600,
	))

	_, err = forceDeleteFolder(
		context.Background(),
		DeleteOptions{
			DevsyConfig: &config.Config{DefaultContext: testDefaultContext},
			quiescer:    testQuiescer(func(context.Context, string) error { return nil }),
		},
		brokenWorkspaceID,
	)

	require.NoError(t, err)
	requireGrantRevoked(t, store, grantID, true)
}

// The ID cached in a grant goes stale when the workspace is renamed while the
// gateway is stopped. Workspace A was renamed to B, then a new workspace named
// A with an unreadable record is force-deleted. B's grants must survive.
func TestForceDeleteFolderKeepsGrantsOfRenamedWorkspace(t *testing.T) {
	isolateByUIDHome(t)
	const (
		renamedUID = "uid-renamed"
		newUID     = "uid-new"
		oldName    = "name-a"
		newName    = "name-b"
	)
	saveWorkspace(t, &providerpkg.Workspace{
		ID: newName, UID: renamedUID, Context: testDefaultContext,
	})
	store, grantID := addTestGrant(t, renamedUID, oldName)
	saveWorkspace(t, &providerpkg.Workspace{ID: oldName, UID: newUID, Context: testDefaultContext})
	dir, err := providerpkg.GetWorkspaceDir(testDefaultContext, oldName)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, providerpkg.WorkspaceConfigFile), []byte("{not json"), 0o600,
	))

	_, err = forceDeleteFolder(
		context.Background(),
		DeleteOptions{
			DevsyConfig: &config.Config{DefaultContext: testDefaultContext},
			quiescer:    testQuiescer(func(context.Context, string) error { return nil }),
		},
		oldName,
	)

	require.NoError(t, err)
	requireGrantRevoked(t, store, grantID, false)
}

// Workspace A was renamed to B while the gateway was stopped, so its grants
// still name A. B's record is then unreadable and B is force-deleted: no UID,
// and a revoke by name B matches nothing. Every grant UID in the context must
// still be checked, so the gone UID is revoked and a live one is kept.
func TestForceDeleteFolderRevokesGoneUIDWithStaleGrantName(t *testing.T) {
	isolateByUIDHome(t)
	const (
		goneUID  = "uid-renamed-gone"
		liveUID  = "uid-live"
		staleA   = "name-a"
		renamedB = "name-b"
		liveName = "name-live"
	)
	saveWorkspace(
		t,
		&providerpkg.Workspace{ID: liveName, UID: liveUID, Context: testDefaultContext},
	)
	_, liveGrant := addTestGrant(t, liveUID, "name-stale-live")
	store, goneGrant := addTestGrant(t, goneUID, staleA)
	saveWorkspace(
		t,
		&providerpkg.Workspace{ID: renamedB, UID: goneUID, Context: testDefaultContext},
	)
	dir, err := providerpkg.GetWorkspaceDir(testDefaultContext, renamedB)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, providerpkg.WorkspaceConfigFile), []byte("{not json"), 0o600,
	))

	_, err = forceDeleteFolder(
		context.Background(),
		DeleteOptions{
			DevsyConfig: &config.Config{DefaultContext: testDefaultContext},
			quiescer:    testQuiescer(func(context.Context, string) error { return nil }),
		},
		renamedB,
	)

	require.NoError(t, err)
	requireGrantRevoked(t, store, goneGrant, true)
	requireGrantRevoked(t, store, liveGrant, false)
}

// The workspace record is removed before the content. A content failure must
// still revoke, and the failure must reach the caller.
func TestForceDeleteFolderRevokesWhenContentCleanupFails(t *testing.T) {
	isolateByUIDHome(t)
	const uid = "uid-content"
	saveWorkspace(t, &providerpkg.Workspace{ID: "stuck", UID: uid, Context: testDefaultContext})
	store, grantID := addTestGrant(t, uid, "stuck")
	cleanupErr := errors.New("content cleanup failed")
	original := deleteWorkspaceFolder
	t.Cleanup(func() { deleteWorkspaceFolder = original })
	deleteWorkspaceFolder = func(p clientimplementation.DeleteWorkspaceFolderParams) error {
		p.PreserveContent = true
		if err := original(p); err != nil {
			return err
		}

		return cleanupErr
	}

	_, err := forceDeleteFolder(
		context.Background(),
		DeleteOptions{
			DevsyConfig: &config.Config{DefaultContext: testDefaultContext},
			quiescer:    testQuiescer(func(context.Context, string) error { return nil }),
		},
		"stuck",
	)

	require.ErrorIs(t, err, cleanupErr, "the cleanup failure is kept")
	requireGrantRevoked(t, store, grantID, true)
}

type failingDeleteClient struct {
	*preResolvedDeleteClient
	removeRecord bool
}

func (c *failingDeleteClient) Delete(context.Context, client.DeleteOptions) error {
	if c.removeRecord {
		if err := clientimplementation.DeleteWorkspaceFolder(
			clientimplementation.DeleteWorkspaceFolderParams{
				Context: c.config.Context, WorkspaceID: c.workspaceID, PreserveContent: true,
			},
		); err != nil {
			return err
		}
	}

	return errors.New("content cleanup failed")
}

func TestDeleteRevokesWhenRecordWasRemovedBeforeFailure(t *testing.T) {
	for _, tc := range []struct {
		name         string
		removeRecord bool
	}{
		{name: "record removed", removeRecord: true},
		{name: "record kept"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateByUIDHome(t)
			const uid = "uid-partial"
			ws := &providerpkg.Workspace{
				ID: partialWorkspaceID, UID: uid, Context: testDefaultContext,
			}
			saveWorkspace(t, ws)
			store, grantID := addTestGrant(t, uid, partialWorkspaceID)
			fake := &failingDeleteClient{
				preResolvedDeleteClient: &preResolvedDeleteClient{
					workspaceID: partialWorkspaceID, config: ws,
				},
				removeRecord: tc.removeRecord,
			}

			_, err := Delete(context.Background(), DeleteOptions{
				DevsyConfig: &config.Config{
					DefaultContext: testDefaultContext,
					Contexts:       map[string]*config.ContextConfig{testDefaultContext: {}},
				},
				Client:   fake,
				Force:    true,
				quiescer: testQuiescer(func(context.Context, string) error { return nil }),
			})

			require.ErrorContains(t, err, "content cleanup failed")
			requireGrantRevoked(t, store, grantID, tc.removeRecord)
		})
	}
}

// A delete interrupted by the caller (Ctrl-C) must still reach the worker.
func TestRevokeGatewayAccessIgnoresCallerCancellation(t *testing.T) {
	var gotCtxErr error
	byUID, gone := revokeByUID, revokeGone
	t.Cleanup(func() { revokeByUID, revokeGone = byUID, gone })
	revokeByUID = func(ctx context.Context, _, _ string) error {
		gotCtxErr = ctx.Err()
		return nil
	}
	revokeGone = func(ctx context.Context, _ string) error {
		gotCtxErr = ctx.Err()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for _, uid := range []string{"uid-1", ""} {
		gotCtxErr = context.Canceled
		revokeGatewayAccessByUID(ctx, testDefaultContext, uid, "ws")
		require.NoError(t, gotCtxErr, "uid %q: the revoke context must not be canceled", uid)
	}
}
