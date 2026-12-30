package up

import (
	"context"
	"os"
	"testing"

	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

type rebuildWaitingClient struct {
	*fakeRunClient
	beforeLock func()
}

func (c *rebuildWaitingClient) Lock(context.Context) error {
	c.beforeLock()
	return nil
}

func TestRebuildDoesNotUseDeletedOrReplacedWorkspace(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		replace bool
	}{
		{name: "deleted"},
		{name: "replaced", replace: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			isolateDevsyHome(t)
			original := newRunClient(t)
			ws := original.workspace
			dir, err := provider.GetWorkspaceDir(ws.Context, ws.ID)
			require.NoError(t, err)
			client := &rebuildWaitingClient{
				fakeRunClient: original,
				beforeLock: func() {
					require.NoError(t, os.RemoveAll(dir))
					if scenario.replace {
						replacement := *ws
						replacement.UID = "replacement-uid"
						require.NoError(t, provider.SaveWorkspaceConfig(&replacement))
					}
				},
			}
			cmd := &UpCmd{}
			cmd.Recreate = true

			_, err = cmd.devsyUp(t.Context(), testConfig(), client)

			require.Empty(t, original.upOptions, "rebuild ran against a stale workspace")
			require.Error(t, err)
		})
	}
}
