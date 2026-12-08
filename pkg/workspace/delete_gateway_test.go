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
