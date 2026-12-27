package devcontainer

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	composetypes "github.com/compose-spec/compose-go/v2/types"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
)

func prepareTargetTestBuild(t *testing.T, content, target string) (composeBuildInfo, error) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(
		t,
		os.WriteFile(filepath.Join(dir, structuralDockerfile), []byte(content), 0o600),
	)
	r := newTestRunner(&mockDriver{})
	r.imageBackend = &separateImages{details: &config.ImageDetails{
		ID: alpine, OS: "linux", Architecture: testArch,
	}}
	service := &composetypes.ServiceConfig{}
	service.Build = &composetypes.BuildConfig{
		Context: dir, Dockerfile: structuralDockerfile, Target: target,
	}
	return r.prepareComposeDockerfileBuildInfo(
		context.Background(),
		&config.SubstitutionContext{},
		service,
	)
}

func TestPrepareComposeDockerfileBuildInfoTargets(t *testing.T) {
	tests := []struct {
		name, content, target, expectedTarget, expectedUser string
		modified                                            bool
	}{
		{
			"explicit target",
			"FROM alpine AS builder\nUSER builder-user\nFROM alpine\nUSER final-user\n",
			"builder", "builder", "builder-user", false,
		},
		{
			"unnamed final stage",
			"FROM alpine\nUSER final-user\n",
			"", config.DockerfileDefaultTarget, "final-user", true,
		},
		{
			"named final stage",
			"FROM alpine AS final\nUSER final-user\n",
			"", "final", "final-user", false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, err := prepareTargetTestBuild(t, tt.content, tt.target)
			require.NoError(t, err)
			require.Equal(t, tt.expectedTarget, info.buildTarget)
			require.NotNil(t, info.imageBuildInfo)
			require.NotNil(t, info.imageBuildInfo.Dockerfile)
			require.Equal(t, tt.expectedUser, info.imageBuildInfo.User)
			if tt.modified {
				require.NotEqual(t, tt.content, info.dockerfileContents)
				require.Contains(t, info.dockerfileContents, "AS "+config.DockerfileDefaultTarget)
				require.NotContains(
					t,
					info.imageBuildInfo.Dockerfile.StagesByTarget,
					config.DockerfileDefaultTarget,
				)
			} else {
				require.Equal(t, tt.content, info.dockerfileContents)
			}
		})
	}
}

func TestPrepareComposeDockerfileBuildInfoTargetErrors(t *testing.T) {
	tests := []struct {
		name, content, target, message string
	}{
		{"no FROM", "RUN echo hi\n", "", "no FROM statement in dockerfile"},
		{
			"missing target",
			"FROM alpine AS builder\n",
			"no-such-stage",
			"build target does not exist",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, err := prepareTargetTestBuild(t, tt.content, tt.target)
			require.EqualError(t, err, tt.message)
			require.Equal(t, composeBuildInfo{}, info)
		})
	}
}
