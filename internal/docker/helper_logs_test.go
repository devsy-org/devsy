package docker

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTailContainerLogs_RedactsPerLine(t *testing.T) {
	t.Setenv("API_TOKEN", "synthetic-env-value")
	bin := writeScript(t, t.TempDir(), "docker-fake", `#!/bin/sh
for i in 1 2 3 4 5 6; do echo "Container started"; echo "version GLIBC_2.38 not found"; done
echo "Authorization: Bearer synthetic-header-value"
echo "token is synthetic-env-value"
echo "engine is synthetic-engine-value"
`)
	helper := &DockerHelper{
		DockerCommand: bin,
		Environment:   []string{"ENGINE_TOKEN=synthetic-engine-value"},
	}

	got := helper.tailContainerLogs(context.Background(), "id", 20)

	assert.Equal(t, 6, strings.Count(got, "version GLIBC_2.38 not found"))
	assert.NotContains(t, got, "synthetic-header-value")
	assert.NotContains(t, got, "synthetic-env-value")
	assert.NotContains(t, got, "synthetic-engine-value")
}
