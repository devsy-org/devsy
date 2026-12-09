package workspace

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

// semaphoreDeleteClient models the workspace lock as a one-slot semaphore that
// honours ctx, so a lock wait can time out instead of blocking for minutes.
type semaphoreDeleteClient struct {
	preResolvedDeleteClient
	slot     chan struct{}
	acquired chan struct{}
	once     sync.Once
	mu       sync.Mutex
	unlocks  int
}

func (c *semaphoreDeleteClient) Lock(ctx context.Context) error {
	select {
	case c.slot <- struct{}{}:
		c.once.Do(func() { close(c.acquired) })
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *semaphoreDeleteClient) Unlock() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unlocks++
	select {
	case <-c.slot:
	default:
	}
}

func (c *semaphoreDeleteClient) unlockCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.unlocks
}

// Rename holds the presentation lock and then waits for the workspace lock.
// Delete must not hold the workspace lock while it waits for the presentation
// lock in its orphan sweep, or the two stall each other.
func TestDelete_ReleasesWorkspaceLockBeforeOrphanSweep(t *testing.T) {
	setupTestPathManager(t)

	fake := &semaphoreDeleteClient{
		slot:     make(chan struct{}, 1),
		acquired: make(chan struct{}),
	}
	fake.workspaceID = chosen
	fake.config = &provider.Workspace{ID: chosen, Context: testDefaultContext}
	devsyConfig := &config.Config{
		DefaultContext: testDefaultContext,
		Contexts:       map[string]*config.ContextConfig{testDefaultContext: {}},
	}

	// Act as Rename: hold the presentation lock before Delete reaches its sweep.
	unlockPresentation, err := lockPresentation()
	require.NoError(t, err)
	t.Cleanup(unlockPresentation)

	done := make(chan error, 1)
	go func() {
		_, err := Delete(context.Background(), DeleteOptions{
			DevsyConfig: devsyConfig,
			Client:      fake,
			Force:       true,
		})
		done <- err
	}()

	select {
	case <-fake.acquired:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "delete never took the workspace lock")
	}

	// Rename's next step. It must succeed while Delete waits on the presentation lock.
	lockCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, fake.Lock(lockCtx), "workspace lock still held by delete during the sweep")
	fake.Unlock()

	unlockPresentation()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "delete did not finish after the presentation lock was released")
	}
	require.Equal(t, 2, fake.unlockCount(), "delete must unlock the workspace exactly once")
}
