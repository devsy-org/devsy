package up

import (
	"context"
	"testing"

	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type lockedStatusClient struct {
	client2.BaseWorkspaceClient
	status client2.Status
	locked bool
}

func (c *lockedStatusClient) Lock(context.Context) error {
	c.locked = true
	return nil
}

func (c *lockedStatusClient) Unlock() { c.locked = false }

func (c *lockedStatusClient) Status(
	_ context.Context,
	options client2.StatusOptions,
) (client2.Status, error) {
	if !options.ContainerStatus {
		return client2.StatusRunning, nil
	}
	return c.status, nil
}

func TestAnAddressIsPublishedUnderTheLockOnlyWhileTheWorkspaceIsUp(t *testing.T) {
	for status, published := range map[client2.Status]bool{
		client2.StatusRunning:  true,
		client2.StatusStopped:  false,
		client2.StatusNotFound: false,
		client2.StatusBusy:     false,
	} {
		client := &lockedStatusClient{status: status}
		url, err := publishWhileUp(context.Background(), client, func() (string, error) {
			assert.True(t, client.locked)
			return "url", nil
		})
		require.NoError(t, err)
		assert.Equal(t, published, url == "url", status)
		assert.False(t, client.locked)
	}
}
