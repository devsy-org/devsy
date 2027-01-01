package core

import (
	"context"
	"testing"

	"github.com/devsy-org/devsy/internal/workspaceaddress"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stateClient struct {
	client.BaseWorkspaceClient
	state client.Status
}

func (c *stateClient) Status(context.Context, client.StatusOptions) (client.Status, error) {
	return c.state, nil
}

func (c *stateClient) Context() string   { return config.DefaultContext }
func (c *stateClient) Workspace() string { return "api" }

func TestStoppingAStoppedWorkspaceRemovesItsAddress(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	registry, err := workspaceaddress.Open()
	require.NoError(t, err)
	_, err = registry.Register(context.Background(), config.DefaultContext, "api")
	require.NoError(t, err)

	s := &stopper{client: &stateClient{state: client.StatusStopped}}
	require.Error(t, s.checkRunning(context.Background()))

	records, err := registry.List()
	require.NoError(t, err)
	assert.Empty(t, records)
}
