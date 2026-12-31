package hooktarget

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
)

func TestManagedOverrideWithoutInspection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "extra.json")
	data := `{"remoteEnv":{"CHOICE":"override","EMPTY":"","CLEARED":null}}`
	require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
	helper := &docker.DockerHelper{DockerCommand: filepath.Join(t.TempDir(), "unavailable")}
	result := &config.Result{
		ContainerDetails: &config.ContainerDetails{ID: "recorded"},
		MergedConfig:     &config.MergedDevContainerConfig{},
	}
	result.MergedConfig.RemoteEnv = map[string]*string{
		"SAVED":   new("${containerEnv:NESTED}"),
		"CHOICE":  new("old"),
		"CLEARED": new("old"),
	}
	require.NoError(t, ApplyOverride(t.Context(), helper, result, path))
	want := map[string]*string{
		"SAVED":   new("${containerEnv:NESTED}"),
		"CHOICE":  new("override"),
		"EMPTY":   new(""),
		"CLEARED": nil,
	}
	require.Equal(t, want, result.MergedConfig.RemoteEnv)
	data = `{"remoteEnv":{"CHOICE":"${containerEnv:NAME}"}}`
	require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
	require.ErrorContains(
		t,
		ApplyOverride(t.Context(), helper, result, path),
		"inspect container recorded",
	)
	require.Equal(t, want, result.MergedConfig.RemoteEnv)
}
