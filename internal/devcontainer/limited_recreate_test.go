package devcontainer

import (
	"context"
	"testing"

	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/stretchr/testify/require"
)

type limitedDriver struct {
	driver.Driver
}

func (limitedDriver) FindDevContainer(context.Context, string) (*config.ContainerDetails, error) {
	return &config.ContainerDetails{
		NetworkSettings: &config.ContainerNetworks{
			Networks: map[string]struct{}{(&netlimit.State{UID: "u"}).Network(): {}},
		},
	}, nil
}

func TestLimitedWorkspaceIsNotRecreated(t *testing.T) {
	r := &runner{driver: limitedDriver{}}
	require.ErrorIs(t, r.deleteForRecreate(t.Context()), netlimit.ErrLimitedChange)
}
