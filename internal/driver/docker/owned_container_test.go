package docker

import (
	"testing"

	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
)

func TestSelectOwnedContainerDuringRemoval(t *testing.T) {
	var removing, peer config.ContainerDetails
	removing.State.Status = config.ContainerStatusRemoving
	peer.ID = "unrelated"
	d := dockerDriver{IDLabels: []string{"project=shared"}}
	got, err := d.selectOwnedContainer("workspace", []config.ContainerDetails{removing})
	require.NoError(t, err)
	require.Nil(t, got)
	got, err = d.selectOwnedContainer("workspace", []config.ContainerDetails{removing, peer})
	require.ErrorContains(t, err, "--id-label")
	require.Nil(t, got)
}

func TestSelectOwnedContainer(t *testing.T) {
	const workspace = "current"
	container := func(id, owner string) config.ContainerDetails {
		var details config.ContainerDetails
		details.ID = id
		details.Config.Labels = map[string]string{"pair": "one=two", "empty": ""}
		if owner != "" {
			details.Config.Labels[pkgconfig.DockerWorkspaceIDLabel] = owner
		}
		return details
	}
	legacy := container("recorded", "")
	peer := container("peer", "")
	owned := container("owned", workspace)
	missing := container("recorded", "")
	delete(missing.Config.Labels, "empty")
	for _, tc := range []struct {
		name       string
		saved      string
		candidates []config.ContainerDetails
		want       string
	}{
		{"unbound", "", []config.ContainerDetails{legacy}, ""},
		{"legacy", legacy.ID, []config.ContainerDetails{peer, legacy}, legacy.ID},
		{"missing legacy", legacy.ID, []config.ContainerDetails{peer}, ""},
		{"missing label", legacy.ID, []config.ContainerDetails{missing}, ""},
		{"foreign owner", legacy.ID, []config.ContainerDetails{container(legacy.ID, "other")}, ""},
		{"recreated", legacy.ID, []config.ContainerDetails{peer, owned}, owned.ID},
		{"ambiguous", legacy.ID, []config.ContainerDetails{legacy, owned}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := dockerDriver{
				IDLabels:             []string{"pair=one=two", "empty="},
				lifecycleContainerID: tc.saved,
			}
			got, err := d.selectOwnedContainer(workspace, tc.candidates)
			if tc.want == "" {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "one=two")
				require.Nil(t, got)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got.ID)
		})
	}
}
