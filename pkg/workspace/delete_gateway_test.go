package workspace

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/gateway"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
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
		ID: "broken", UID: uid, Context: testDefaultContext,
	})
	store, err := gateway.OpenDefault()
	require.NoError(t, err)
	ctl := &gateway.Controller{Store: store}
	spec := gateway.GrantSpec{
		Label: "laptop", Context: testDefaultContext, WorkspaceUID: uid, WorkspaceID: "broken",
		Identity:  gateway.Identity{User: "dev", UID: 1000, GID: 1000},
		PublicKey: testGatewayKey(t),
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
		"broken",
	)

	require.NoError(t, err)
	require.Equal(t, "broken", id)
	p, err := store.Load()
	require.NoError(t, err)
	g, ok := p.FindGrant(grantID)
	require.True(t, ok)
	require.True(t, g.Revoked, "the forced-folder path must revoke like the client path")
}

const importedWorkspaceID = "imported"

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
		Label:        "laptop",
		Context:      testDefaultContext,
		WorkspaceUID: uid,
		WorkspaceID:  importedWorkspaceID,
		Identity:     gateway.Identity{User: "dev", UID: 1000, GID: 1000},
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
