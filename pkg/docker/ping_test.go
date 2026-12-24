//go:build !windows

package docker

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPingErrorLeavesOutClientDetails(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "docker")
	script := "#!/bin/sh\necho 'Client: Docker Engine'\necho 'failed to connect to the docker API' >&2\nexit 1\n"
	require.NoError(t, os.WriteFile(fake, []byte(script), 0o700)) // #nosec G306

	raw, err := (&DockerHelper{DockerCommand: fake}).ping(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to connect to the docker API")
	assert.NotContains(t, err.Error(), "Client: Docker Engine")
	assert.Contains(t, raw, "Client: Docker Engine")
}
