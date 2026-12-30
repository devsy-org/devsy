package up

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/wslg"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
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

func TestPrepareClientCreateOnlyRefusesConcurrentOwner(t *testing.T) {
	setupUpTestHome(t)
	client := newFailingProjectWorkspace(t)
	cmd := &UpCmd{
		GlobalFlags: &flags.GlobalFlags{}, createOnly: true,
		resolveWorkspace: func(
			_ context.Context, _ *config.Config, params workspace.ResolveParams,
		) (client2.BaseWorkspaceClient, error) {
			require.True(t, params.CreateOnly)
			client.config.ID, client.config.UID = params.DesiredID, "other-owner"
			return client, nil
		},
	}
	cmd.ID = testFreshID
	_, err := cmd.prepareClient(t.Context(), testConfig(), []string{t.TempDir()})
	require.ErrorContains(t, err, "already exists")
	require.False(t, client.deleted)
	require.False(t, cmd.createdWorkspace)
}

func TestCreateOnlyRequiresExplicitIDAndGeneratedUID(t *testing.T) {
	for _, args := range [][]string{{}, {"--id", testFreshID}} {
		global := &flags.GlobalFlags{}
		if len(args) > 0 {
			global.UID = "other-owner"
		}
		cmd := NewUpCmd(global)
		cmd.SetArgs(append(args, "--create-only", t.TempDir()))
		require.ErrorContains(t, cmd.Execute(), "--create-only requires")
	}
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

// orderedDeleteClient fails graceful deletes and records every call.
type orderedDeleteClient struct {
	fakeWorkspaceClient
	calls       []client2.DeleteOptions
	gracefulErr error
	forceErr    error
}

func (c *orderedDeleteClient) Delete(_ context.Context, opts client2.DeleteOptions) error {
	c.calls = append(c.calls, opts)
	if opts.Force {
		return c.forceErr
	}
	return c.gracefulErr
}

func newWSLgFailingConfig() *config.Config {
	cfg := testConfig()
	cfg.Current().Options = map[string]config.OptionValue{
		config.ContextOptionWSLgEnabled: {Value: config.BoolTrue},
	}
	return cfg
}

func TestPostResolveWorkspace_CleanupTriesGracefulDeleteBeforeForce(t *testing.T) {
	logs := log.InitTestObserved(t, zapcore.WarnLevel)
	client := &orderedDeleteClient{gracefulErr: errors.New("provider unreachable")}
	client.config = &provider.Workspace{
		ID:      "ws-1",
		Machine: provider.WorkspaceMachineConfig{ID: "machine-1"},
	}

	err := (&UpCmd{}).postResolveWorkspace(
		context.Background(), newWSLgFailingConfig(), client, false,
	)

	require.ErrorIs(t, err, wslg.ErrUnsupported)
	require.Len(t, client.calls, 2)
	require.False(t, client.calls[0].Force, "first delete must be graceful")
	require.True(t, client.calls[1].Force, "force is only the fallback")
	warnings := logs.FilterLevelExact(zapcore.WarnLevel).All()
	require.Len(t, warnings, 1, "unconfirmed delete must warn")
	require.Contains(t, warnings[0].Message, "machine-1")
	require.Contains(t, warnings[0].Message, "ws-1")
}

func TestPostResolveWorkspace_CleanupStopsAfterGracefulDeleteSucceeds(t *testing.T) {
	logs := log.InitTestObserved(t, zapcore.WarnLevel)
	client := &orderedDeleteClient{}
	client.config = &provider.Workspace{ID: "ws-1"}

	err := (&UpCmd{}).postResolveWorkspace(
		context.Background(), newWSLgFailingConfig(), client, false,
	)

	require.ErrorIs(t, err, wslg.ErrUnsupported)
	require.Len(t, client.calls, 1)
	require.False(t, client.calls[0].Force)
	require.Zero(t, logs.Len())
}
