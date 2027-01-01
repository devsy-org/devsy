package workspaceaddress

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/gofrs/flock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWithdrawingTheLastAddressWaitsForTheRouterToExit(t *testing.T) {
	ctx := context.Background()
	t.Setenv(config.EnvHome, t.TempDir())
	require.NoError(t, provider.SaveWorkspaceConfig(
		&provider.Workspace{ID: testWorkspace, Context: config.DefaultContext}))
	registry := Registry{dir: filepath.Join(t.TempDir(), "addresses")}
	_, err := registry.Register(ctx, config.DefaultContext, testWorkspace)
	require.NoError(t, err)
	port, err := freeLoopbackPort(ctx)
	require.NoError(t, err)

	router := NewRouter(registry, nil, port)
	exited := make(chan error, 1)
	go func() { exited <- router.Run(ctx) }()
	require.Eventually(t, func() bool {
		_, running := registry.probeRouter(ctx)
		return running
	}, 5*time.Second, routerStartPoll)

	require.NoError(t, registry.Withdraw(ctx, config.DefaultContext, testWorkspace))

	lock := flock.New(filepath.Join(registry.dir, routerLockName))
	free, err := lock.TryLock()
	require.NoError(t, err)
	assert.True(t, free)
	require.NoError(t, lock.Unlock())
	assert.NoError(t, <-exited)
}

func TestAnUnusedPortIsOnlyRejectedWhileAddressesAreOn(t *testing.T) {
	for enabled, rejected := range map[string]bool{config.BoolFalse: false, "true": true} {
		devsyConfig := &config.Config{
			DefaultContext: config.DefaultContext,
			Contexts: map[string]*config.ContextConfig{config.DefaultContext: {
				Options: map[string]config.OptionValue{
					config.ContextOptionWorkspaceAddresses:   {Value: enabled},
					config.ContextOptionWorkspaceAddressPort: {Value: "invalid"},
				},
			}},
		}
		_, err := LoadSettings(devsyConfig)
		assert.Equal(t, rejected, err != nil, enabled)
	}
}
