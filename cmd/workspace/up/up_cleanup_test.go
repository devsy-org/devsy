package up

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/devsy-org/devsy/pkg/wslg"
	"github.com/stretchr/testify/require"
)

// A concurrent up creates the workspace after prepareClient's early existence
// check. The resolver loads that workspace (other UID), then a post-resolve
// step fails: the other up's workspace must survive.
func TestPrepareClient_WorkspaceCreatedByConcurrentUpNotDeletedOnError(t *testing.T) {
	setupUpTestHome(t)
	client := newFailingProjectWorkspace(t)
	args := []string{t.TempDir()}
	cmd := &UpCmd{
		GlobalFlags: &flags.GlobalFlags{},
		resolveWorkspace: func(
			_ context.Context,
			_ *config.Config,
			params workspace.ResolveParams,
		) (client2.BaseWorkspaceClient, error) {
			client.config.ID = (&UpCmd{}).targetWorkspaceID(params.Args)
			client.config.UID = "uid-of-the-other-up"
			client.config.Context = defaultValue
			require.NoError(t, provider.SaveWorkspaceConfig(client.config))
			return client, nil
		},
	}

	_, err := cmd.prepareClient(context.Background(), testConfig(), args)
	require.Error(t, err)
	require.False(t, client.deleted, "workspace created by another up must not be deleted")
}

// recordingDeleteClient records the context state seen by Delete.
type recordingDeleteClient struct {
	fakeWorkspaceClient
	ctxErr      error
	hasDeadline bool
	deleteErr   error
}

func (c *recordingDeleteClient) Delete(ctx context.Context, _ client2.DeleteOptions) error {
	c.deleted = true
	c.ctxErr = ctx.Err()
	_, c.hasDeadline = ctx.Deadline()
	return c.deleteErr
}

func TestPostResolveWorkspace_CleanupRunsOnDetachedContextAndSurfacesDeleteError(t *testing.T) {
	cfg := testConfig()
	cfg.Current().Options = map[string]config.OptionValue{
		config.ContextOptionWSLgEnabled: {Value: config.BoolTrue},
	}
	errDelete := errors.New("delete failed")
	client := &recordingDeleteClient{deleteErr: errDelete}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Ctrl-C arrived before cleanup.

	start := time.Now()
	err := (&UpCmd{}).postResolveWorkspace(ctx, cfg, client, false)

	require.ErrorIs(t, err, wslg.ErrUnsupported)
	require.ErrorIs(t, err, errDelete, "delete error must be surfaced")
	require.True(t, client.deleted)
	require.NoError(t, client.ctxErr, "cleanup must not inherit the cancelled context")
	require.True(t, client.hasDeadline, "cleanup must be bounded by a timeout")
	require.Less(t, time.Since(start), cleanupTimeout)
}
