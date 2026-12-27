package imagebuild

import (
	"testing"

	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/devsy-org/devsy/internal/pool/specbuild"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
)

func settings(
	t *testing.T,
	merged *config.MergedDevContainerConfig,
) (finalImage, error) {
	t.Helper()
	plan := &buildPlan{req: specbuild.ImageRequest{WorkspaceFolder: "/workspaces/app"}}
	details := &config.ImageDetails{Config: config.ImageDetailsConfig{
		User: "base", Env: []string{"PATH=/usr/bin"},
	}}
	return finalSettings(plan, merged, details)
}

func TestFinalImageAppliesUserEnvAndHooks(t *testing.T) {
	merged := &config.MergedDevContainerConfig{}
	merged.RemoteUser = "vscode"
	merged.ContainerEnv = map[string]string{"APP_PATH": "${containerEnv:PATH}:/opt"}
	merged.RemoteEnv = map[string]*string{"QUOTED": new(`a "b" $c \d`)}
	merged.Mounts = []*config.Mount{{Type: "volume", Target: "/cache"}}
	merged.PostCreateCommands = []types.LifecycleHook{{"b": {"touch", "two"}, "a": {"echo 'one'"}}}
	merged.PostStartCommands = []types.LifecycleHook{{"": {"echo start"}}}
	image, err := settings(t, merged)
	require.NoError(t, err)
	dockerfile, err := image.dockerfile("base:tag")
	require.NoError(t, err)
	require.Contains(t, dockerfile, `ENV APP_PATH="/usr/bin:/opt"`)
	require.Contains(t, dockerfile, `ENV QUOTED="a \"b\" \$c \\d"`)
	require.Contains(t, dockerfile, "USER vscode\nWORKDIR /workspaces/app\n")
	require.Contains(t, dockerfile, `VOLUME ["/cache"]`)
	require.Contains(t, dockerfile, "ENTRYPOINT")
	scripts := image.scripts()
	require.Contains(t, scripts[setupScript], "/bin/sh -c 'echo '\"'\"'one'\"'\"''\ntouch two\n")
	require.Contains(t, scripts[runScript], "/bin/sh -c 'echo start' >&2\nexec \"$@\"\n")
}

func TestFinalImageRefusesUnsafeSettings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*config.MergedDevContainerConfig)
		reason spawnpolicy.Reason
	}{
		{"bind mount", func(m *config.MergedDevContainerConfig) {
			m.Mounts = []*config.Mount{{Type: "bind", Source: "/x", Target: "/x"}}
		}, spawnpolicy.ReasonMount},
		{"newline in env", func(m *config.MergedDevContainerConfig) {
			m.ContainerEnv = map[string]string{"A": "1\nRUN true"}
		}, spawnpolicy.ReasonEnv},
		{"injected user", func(m *config.MergedDevContainerConfig) {
			m.RemoteUser = "root\nRUN true"
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			merged := &config.MergedDevContainerConfig{}
			tc.change(merged)
			_, err := settings(t, merged)
			require.Error(t, err)
			if tc.reason != "" {
				var refusal *spawnpolicy.Refusal
				require.ErrorAs(t, err, &refusal)
				require.Equal(t, tc.reason, refusal.Reason)
			}
		})
	}
}

func TestInheritedPrivilegeIsRefused(t *testing.T) {
	merged := &config.MergedDevContainerConfig{}
	merged.Privileged = new(true)
	require.ErrorContains(t, Builder{}.check(merged), "privileged")

	var warnings []string
	merged = &config.MergedDevContainerConfig{}
	merged.CapAdd = []string{"SYS_PTRACE"}
	builder := Builder{Warn: func(s string) { warnings = append(warnings, s) }}
	require.NoError(t, builder.check(merged))
	require.Len(t, warnings, 1)
}
