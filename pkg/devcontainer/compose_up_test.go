package devcontainer

import (
	"testing"

	composetypes "github.com/compose-spec/compose-go/v2/types"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

const (
	composeUpTestWorkspaceID  = "workspace-name"
	composeUpTestWorkspaceUID = "workspace-uid"
	composeUpTestUserKey      = "FOO"
	composeUpTestUserValue    = "bar"
)

func generateComposeTestEnvironment(
	t *testing.T,
	workspaceConfig *provider.AgentWorkspaceInfo,
	containerEnv map[string]string,
) composetypes.MappingWithEquals {
	t.Helper()
	workspaceConfig.CLIOptions.GPUAvailability = stringFalse
	r := &runner{workspaceConfig: workspaceConfig}
	mergedConfig := &config.MergedDevContainerConfig{}
	mergedConfig.ContainerEnv = containerEnv
	project := r.generateDockerComposeUpProject(&composeUpParams{
		parsedConfig: &config.SubstitutedConfig{Config: &config.DevContainerConfig{}},
		composeService: &composetypes.ServiceConfig{
			Name: composeSecretTestServiceName,
		},
		imageDetails: &config.ImageDetails{},
		mergedConfig: mergedConfig,
	})
	return project.Services[composeSecretTestServiceName].Environment
}

func testWorkspaceInfo() *provider.AgentWorkspaceInfo {
	return &provider.AgentWorkspaceInfo{
		Workspace: &provider.Workspace{
			ID:  composeUpTestWorkspaceID,
			UID: composeUpTestWorkspaceUID,
		},
	}
}

func userContainerEnv() map[string]string {
	return map[string]string{composeUpTestUserKey: composeUpTestUserValue}
}

func requireEnvValue(t *testing.T, env composetypes.MappingWithEquals, key, want string) {
	t.Helper()
	got, ok := env[key]
	require.True(t, ok, "%s missing from environment", key)
	require.NotNil(t, got)
	require.Equal(t, want, *got)
}

func TestGenerateDockerComposeUpProjectInjectsWorkspaceIdentity(t *testing.T) {
	env := generateComposeTestEnvironment(t, testWorkspaceInfo(), nil)
	requireEnvValue(t, env, pkgconfig.EnvWorkspaceID, composeUpTestWorkspaceID)
	requireEnvValue(t, env, pkgconfig.EnvWorkspaceUID, composeUpTestWorkspaceUID)
}

func TestGenerateDockerComposeUpProjectPreservesUserContainerEnv(t *testing.T) {
	env := generateComposeTestEnvironment(t, testWorkspaceInfo(), userContainerEnv())
	requireEnvValue(t, env, composeUpTestUserKey, composeUpTestUserValue)
	requireEnvValue(t, env, pkgconfig.EnvWorkspaceID, composeUpTestWorkspaceID)
}

func TestGenerateDockerComposeUpProjectWorkspaceIdentityWinsOverUserEnv(t *testing.T) {
	env := generateComposeTestEnvironment(t, testWorkspaceInfo(), map[string]string{
		pkgconfig.EnvWorkspaceID:  "user-id",
		pkgconfig.EnvWorkspaceUID: "user-uid",
	})
	requireEnvValue(t, env, pkgconfig.EnvWorkspaceID, composeUpTestWorkspaceID)
	requireEnvValue(t, env, pkgconfig.EnvWorkspaceUID, composeUpTestWorkspaceUID)
}

func TestGenerateDockerComposeUpProjectPassesTheTelemetryOptOut(t *testing.T) {
	tests := map[string]struct {
		disable, doNotTrack string
		want                map[string]string
	}{
		"do not track": {
			doNotTrack: "1",
			want:       map[string]string{pkgconfig.EnvDoNotTrack: "1"},
		},
		"do not track true in any case": {
			doNotTrack: "True",
			want:       map[string]string{pkgconfig.EnvDoNotTrack: "1"},
		},
		"disable flag": {
			disable: pkgconfig.BoolTrue,
			want:    map[string]string{pkgconfig.EnvDisableTelemetry: pkgconfig.BoolTrue},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv(pkgconfig.EnvDisableTelemetry, tt.disable)
			t.Setenv(pkgconfig.EnvDoNotTrack, tt.doNotTrack)
			t.Setenv(pkgconfig.EnvTelemetryDistinctID, "host-distinct-id")
			env := generateComposeTestEnvironment(t, testWorkspaceInfo(), map[string]string{
				pkgconfig.EnvDoNotTrack: "0",
			})
			for key, value := range tt.want {
				requireEnvValue(t, env, key, value)
			}
			require.NotContains(t, env, pkgconfig.EnvTelemetryDistinctID)
		})
	}
}

func TestGenerateDockerComposeUpProjectLeavesTelemetryEnvAloneWithoutAnOptOut(t *testing.T) {
	t.Setenv(pkgconfig.EnvDisableTelemetry, "")
	t.Setenv(pkgconfig.EnvDoNotTrack, "0")
	t.Setenv(pkgconfig.EnvTelemetryDistinctID, "host-distinct-id")
	env := generateComposeTestEnvironment(t, testWorkspaceInfo(), map[string]string{
		pkgconfig.EnvDoNotTrack: "0",
	})
	requireEnvValue(t, env, pkgconfig.EnvDoNotTrack, "0")
	require.NotContains(t, env, pkgconfig.EnvDisableTelemetry)
	require.NotContains(t, env, pkgconfig.EnvTelemetryDistinctID)
}

func TestGenerateDockerComposeUpProjectDoesNotMutateMergedContainerEnv(t *testing.T) {
	containerEnv := userContainerEnv()
	generateComposeTestEnvironment(t, testWorkspaceInfo(), containerEnv)
	require.Equal(t, userContainerEnv(), containerEnv)
}

func TestGenerateDockerComposeUpProjectWithoutWorkspaceConfig(t *testing.T) {
	for name, workspaceConfig := range map[string]*provider.AgentWorkspaceInfo{
		"no workspace":  {},
		"empty details": {Workspace: &provider.Workspace{}},
	} {
		t.Run(name, func(t *testing.T) {
			env := generateComposeTestEnvironment(t, workspaceConfig, userContainerEnv())
			requireEnvValue(t, env, composeUpTestUserKey, composeUpTestUserValue)
			require.NotContains(t, env, pkgconfig.EnvWorkspaceID)
			require.NotContains(t, env, pkgconfig.EnvWorkspaceUID)
		})
	}
}

func generateComposeTestProject(userNamespace, serviceNamespace string) *composetypes.Project {
	r := &runner{workspaceConfig: testWorkspaceInfo()}
	r.workspaceConfig.CLIOptions.GPUAvailability = stringFalse
	return r.generateDockerComposeUpProject(&composeUpParams{
		parsedConfig: &config.SubstitutedConfig{Config: &config.DevContainerConfig{}},
		composeService: &composetypes.ServiceConfig{
			Name:       composeSecretTestServiceName,
			UserNSMode: serviceNamespace,
		},
		imageDetails:  &config.ImageDetails{},
		mergedConfig:  &config.MergedDevContainerConfig{},
		userNamespace: userNamespace,
	})
}

func TestGenerateDockerComposeUpProjectSetsUserNamespaceOutsideAPod(t *testing.T) {
	project := generateComposeTestProject("keep-id", "")

	require.Equal(t, "keep-id", project.Services[composeSecretTestServiceName].UserNSMode)
	require.Equal(t, map[string]bool{"in_pod": false}, project.Extensions["x-podman"])
}

func TestGenerateDockerComposeUpProjectLeavesUserNamespaceAlone(t *testing.T) {
	for _, project := range []*composetypes.Project{
		generateComposeTestProject("", ""),
		generateComposeTestProject("keep-id", "host"),
	} {
		require.Empty(t, project.Services[composeSecretTestServiceName].UserNSMode)
		require.Empty(t, project.Extensions)
	}
}

func TestComposeContainerUser(t *testing.T) {
	image := &config.ImageDetails{}
	image.Config.User = "image"
	service := &composetypes.ServiceConfig{User: "service"}
	merged := &config.MergedDevContainerConfig{}

	require.Equal(t, "image", composeContainerUser(merged, &composetypes.ServiceConfig{}, image))
	require.Equal(t, "service", composeContainerUser(merged, service, image))
	merged.ContainerUser = "container"
	require.Equal(t, "container", composeContainerUser(merged, service, image))
	merged.RemoteUser = "remote"
	require.Equal(t, "remote", composeContainerUser(merged, service, image))
}
