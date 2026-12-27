//go:build linux

package imagebuild

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/specbuild"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRealWorkspaceImage(t *testing.T) {
	if os.Getenv("DEVSY_POOL_DOCKER") != "1" {
		t.Skip("set DEVSY_POOL_DOCKER=1 to run against native Linux Docker")
	}
	docker := CLI{Log: io.Discard}
	source := filepath.Join(t.TempDir(), "app")
	feature := filepath.Join(source, ".devcontainer", "tool")
	require.NoError(t, os.MkdirAll(feature, 0o750))
	for name, content := range map[string]string{
		"devcontainer-feature.json": `{"id":"tool","version":"1.0.0"}`,
		"install.sh":                "#!/bin/sh\necho feature > /etc/feature\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(feature, name), []byte(content), 0o600))
	}
	conf := &config.DevContainerConfig{}
	conf.Image = "busybox:1.37"
	conf.Features = map[string]any{"./tool": map[string]any{}}
	conf.Mounts = []*config.Mount{{Type: "volume", Target: "/cache"}}
	conf.ContainerEnv = map[string]string{"QUOTED": `a "b" $c`}
	conf.PostCreateCommand = types.LifecycleHook{"": {"echo $QUOTED > /cache/out"}}
	builder := Builder{Docker: docker, Pool: "realbuild", Dir: t.TempDir()}
	got, err := builder.Resolve(t.Context(), specbuild.ImageRequest{
		SourceDir: source, Config: conf, WorkspaceFolder: "/workspaces/app",
		ConfigPath: filepath.Join(source, ".devcontainer", "devcontainer.json"),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancel()
		for _, stage := range []string{"workspace", "features"} {
			assert.NoError(t, docker.Stream(ctx, "image", "rm", builder.tag(stage)))
		}
	})
	args := append(
		[]string{"run", "--rm", "--network", "none", "--entrypoint", got.ExecPrefix[0], got.ID},
		got.ExecPrefix[1:]...)
	args = append(args, "cat", "/etc/feature", "/cache/out")
	out, err := docker.Output(t.Context(), args...)
	require.NoError(t, err)
	require.Equal(t, "feature\na \"b\" $c\n", string(out))
}
