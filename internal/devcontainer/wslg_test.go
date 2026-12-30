package devcontainer

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	composetypes "github.com/compose-spec/compose-go/v2/types"
	"github.com/devsy-org/devsy/internal/compose"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/internal/wslg"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/suite"
	"gopkg.in/yaml.v3"
)

const (
	wslgTestContext      = "wslg-test"
	wslgTestBadFlagValue = "yes"
	wslgTestExternalID   = "external-container"
)

type WSLgSuite struct{ suite.Suite }

func TestWSLgSuite(t *testing.T) { suite.Run(t, new(WSLgSuite)) }

func (s *WSLgSuite) TestSubstitutionIsPerWorkspaceAndDoesNotInjectContainerEnv() {
	first, second := newTestRunner(&mockDriver{}), newTestRunner(&mockDriver{})
	first.workspaceConfig.Workspace = &provider.Workspace{ID: "first"}
	second.workspaceConfig.Workspace = &provider.Workspace{ID: "second"}
	first.wslgSnapshot, second.wslgSnapshot = s.snapshot(":0"), s.snapshot(":1")
	raw := &config.DevContainerConfig{}
	raw.Image = "${localEnv:DEVSY_WSLG_DISPLAY}"
	for _, r := range []*runner{first, second} {
		parsed, ctx, err := r.substitute(
			provider.CLIOptions{InitEnv: []string{"CUSTOM=override"}},
			raw,
		)
		s.Require().NoError(err)
		s.Equal(r.wslgSnapshot.Environment()[wslg.Display], parsed.Config.Image)
		s.Equal("override", ctx.Env[wslgSubstitutionKey("CUSTOM")])
		s.Empty(parsed.Config.ContainerEnv)
		_, ok := ctx.Env[wslgSubstitutionKey(wslg.WaylandDisplay)]
		s.False(ok)
	}
	_, ok := os.LookupEnv(wslg.Display)
	s.False(ok)
}

func (s *WSLgSuite) TestCollisionSources() {
	r := newTestRunner(&mockDriver{})
	s.ErrorIs(
		r.checkWSLgCollisions(provider.CLIOptions{InitEnv: []string{wslg.Display + "="}}),
		wslg.ErrCollision,
	)
	r.workspaceConfig.Agent.Docker.Env = map[string]string{wslg.WaylandDisplay: "private"}
	err := r.checkWSLgCollisions(provider.CLIOptions{})
	s.ErrorIs(err, wslg.ErrCollision)
	s.NotContains(err.Error(), "private")
	r.workspaceConfig.Agent.Docker.Env = nil
	s.T().Setenv(wslg.RuntimeDir, "private")
	err = r.checkWSLgCollisions(provider.CLIOptions{})
	s.ErrorIs(err, wslg.ErrCollision)
	s.NotContains(err.Error(), "private")
}

func (s *WSLgSuite) TestReuseRequiresRecreateForStaleStoppedAndRevoked() {
	r := newTestRunner(&mockDriver{})
	r.wslgSnapshot = s.snapshot(":0")
	labels, err := r.wslgLabels()
	s.Require().NoError(err)
	details := &config.ContainerDetails{}
	details.Config.Labels = labels
	details.State.Status = config.ContainerStatusRunning
	s.NoError(r.checkWSLgReuse(details, false))
	details.State.Status = config.ContainerStatusExited
	s.ErrorContains(r.checkWSLgReuse(details, false), "--recreate")
	s.NoError(r.checkWSLgReuse(details, true))
	details.State.Status = config.ContainerStatusRunning
	r.wslgSnapshot = s.snapshot(":1")
	s.ErrorContains(r.checkWSLgReuse(details, false), "--recreate")
	r.wslgSnapshot = nil
	s.ErrorContains(r.checkWSLgReuse(details, false), "--recreate")
	details.Config.Labels = nil
	s.NoError(r.checkWSLgReuse(details, false))
	r.wslgSnapshot = s.snapshot(":0")
	s.ErrorContains(r.checkWSLgReuse(details, false), "--recreate")
}

func (s *WSLgSuite) TestResumeRejectsStoppedWSLgContainer() {
	r := newTestRunner(&mockDriver{})
	r.wslgSnapshot = s.snapshot(":0")
	labels, err := r.wslgLabels()
	s.Require().NoError(err)
	details := &config.ContainerDetails{}
	details.Config.Labels = labels
	s.ErrorContains(checkWSLgResume(details), "--recreate")
	details.Config.Labels = map[string]string{wslgSnapshotLabel: "{"}
	s.Error(checkWSLgResume(details))
	details.Config.Labels = nil
	s.NoError(checkWSLgResume(details))
}

func (s *WSLgSuite) TestReplayKeepsHelperEnvironmentWithoutRecordedValues() {
	helper := (&compose.ComposeHelper{}).WithInvocationEnvironment(s.snapshot(":0").Environment())
	s.Same(helper, replayComposeEnvironment(helper, nil))
	s.NotSame(helper, replayComposeEnvironment(helper, map[string]string{wslg.Display: ":1"}))
}

func (s *WSLgSuite) TestExternalContainerSkipsReuseCheck() {
	r := newTestRunner(&mockDriver{})
	r.wslgSnapshot = s.snapshot(":0")
	details := &config.ContainerDetails{}
	details.State.Status = config.ContainerStatusRunning
	parsed := &config.SubstitutedConfig{Config: &config.DevContainerConfig{}}
	params := &resolveParams{parsedConfig: parsed, options: UpOptions{}}
	err := r.prepareContainerRecreation(context.Background(), details, params)
	s.ErrorContains(err, "--recreate")
	parsed.Config.ContainerID = wslgTestExternalID
	s.NotContains(
		fmt.Sprint(r.prepareContainerRecreation(context.Background(), details, params)),
		"WSLg",
	)
}

func (s *WSLgSuite) TestEarlyReuseCheckRejectsStoppedContainerBeforeHook() {
	r := newTestRunner(&mockDriver{})
	r.wslgSnapshot = s.snapshot(":0")
	labels, err := r.wslgLabels()
	s.Require().NoError(err)
	details := &config.ContainerDetails{}
	details.Config.Labels = labels
	details.State.Status = config.ContainerStatusExited
	r.driver = &mockDriver{findResult: details}
	devcontainer := &config.DevContainerConfig{}
	err = r.checkWSLgReuseBeforeInitialize(context.Background(), devcontainer, UpOptions{})
	s.ErrorContains(err, "--recreate")
	recreate := UpOptions{Recreate: true}
	s.NoError(r.checkWSLgReuseBeforeInitialize(context.Background(), devcontainer, recreate))
	devcontainer.ContainerID = wslgTestExternalID
	s.NoError(r.checkWSLgReuseBeforeInitialize(context.Background(), devcontainer, UpOptions{}))
}

func (s *WSLgSuite) TestOverlayCheckExemptsAttachedContainer() {
	r := newTestRunner(&mockDriver{})
	r.wslgSnapshot = s.snapshot(":0")
	details := &config.ContainerDetails{}
	details.State.Status = config.ContainerStatusRunning
	r.driver = &mockDriver{findResult: details}
	parsed := &config.SubstitutedConfig{Config: &config.DevContainerConfig{}}
	err := r.checkOverlayRecreation(context.Background(), parsed, UpOptions{})
	s.ErrorContains(err, "--recreate")
	parsed.Config.ContainerID = wslgTestExternalID
	s.NoError(r.checkOverlayRecreation(context.Background(), parsed, UpOptions{}))
}

func (s *WSLgSuite) TestInvocationAcceptsDashPrefixedPaths() {
	invocation := composeInvocation{
		Version:   1,
		Directory: "project",
		Args:      []string{"-f", "-dev.yaml", composeTestEnvFlag, "-local.env"},
	}
	s.NoError(validateComposeInvocation(invocation))
}

func (s *WSLgSuite) TestScopeIgnoresProviderInstallationName() {
	r := newTestRunner(&mockDriver{})
	r.workspaceConfig.Agent = provider.ProviderAgentConfig{
		Driver: provider.DockerDriver,
		Local:  types.StrBool(pkgconfig.BoolTrue),
	}
	r.workspaceConfig.Workspace = &provider.Workspace{
		Provider: provider.WorkspaceProviderConfig{Name: "my-docker"},
	}
	s.True(r.localDockerWSLgScope(provider.CLIOptions{}))
	r.workspaceConfig.Agent.Driver = provider.KubernetesDriver
	s.False(r.localDockerWSLgScope(provider.CLIOptions{}))
}

func (s *WSLgSuite) TestV2InvocationLabelRoundTripAndTeardown() {
	dir := s.T().TempDir()
	base := filepath.Join(dir, "compose.yaml")
	override := filepath.Join(dir, "override.yaml")
	s.Require().
		NoError(os.WriteFile(base, []byte(`services:
  dev:
    image: alpine
    environment:
      DISPLAY: ${DEVSY_WSLG_DISPLAY:?required}
`), 0o600))
	s.Require().
		NoError(os.WriteFile(override, []byte("services:\n  dev:\n    labels: {}\n"), 0o600))
	r := newTestRunner(&mockDriver{})
	r.wslgSnapshot = s.snapshot(":0$literal$$dollars")
	invocation := composeInvocation{
		Version:   2,
		Directory: dir,
		Args:      []string{"-f", base, "-f", override},
		WSLg:      r.wslgReplay(),
	}
	s.Require().
		NoError(recordComposeInvocation(composeInvocationRecord{Path: override, Service: "dev", Invocation: invocation}))
	project, err := compose.LoadProject(s.T().Context(), compose.ProjectLoadOptions{
		Files:   []string{base, override},
		WSLgEnv: r.wslgSnapshot.Environment(),
	})
	s.Require().NoError(err)
	value := project.Services["dev"].Labels[composeInvocationLabel]
	var actual composeInvocation
	s.Require().NoError(json.Unmarshal([]byte(value), &actual))
	s.Equal(invocation, actual)
	details := &config.ContainerDetails{}
	details.Config.Labels = map[string]string{
		pkgconfig.ComposeProjectLabel: wslgTestContext,
		composeInvocationLabel:        value,
	}
	r.driver = &mockDriver{findResult: details}
	// Deliberately clear all discovery state; cleanup uses only recorded input.
	r.wslgSnapshot = nil
	replay, err := r.composeTeardownArgs(context.Background(), wslgTestContext)
	s.Require().NoError(err)
	s.Equal(":0$literal$$dollars", replay.WSLgEnv[wslg.Display])
	s.Equal(append([]string{composeProjectDirFlag, dir}, invocation.Args...), replay.Args)
}

func (s *WSLgSuite) TestCorruptReplayFailsClosed() {
	good := composeInvocation{
		Version:   2,
		Directory: "project",
		Args:      []string{"-f", structuralComposeFile},
		WSLg: &wslgReplay{
			Target:      wslg.Target{Distro: "Ubuntu", User: "alice"},
			Environment: map[string]string{wslg.Display: ":0"},
		},
	}
	s.NoError(validateComposeInvocation(good))
	bad := good
	bad.WSLg = nil
	s.Error(validateComposeInvocation(bad))
	bad = good
	bad.Version = 3
	s.Error(validateComposeInvocation(bad))
	bad = good
	bad.Args = []string{"--privileged", wslgTestBadFlagValue}
	s.Error(validateComposeInvocation(bad))
	bad = good
	bad.WSLg = &wslgReplay{
		Target:      good.WSLg.Target,
		Environment: map[string]string{"SSH_AUTH_SOCK": "private"},
	}
	s.Error(validateComposeInvocation(bad))
	bad = good
	bad.WSLg = &wslgReplay{
		Target:      good.WSLg.Target,
		Environment: map[string]string{wslg.Display: "bad\nvalue"},
	}
	s.Error(validateComposeInvocation(bad))
}

func (s *WSLgSuite) TestContainerEnvSurvivesComposeInterpolation() {
	r := newTestRunner(&mockDriver{})
	r.wslgSnapshot = s.snapshot(":0$literal$$dollars")
	env := map[string]string{"DISPLAY": r.wslgSnapshot.Environment()[wslg.Display]}
	project := &composetypes.Project{
		Services: composetypes.Services{
			"dev": composetypes.ServiceConfig{
				ContainerSpec: composetypes.ContainerSpec{
					Image:       exampleBaseImage,
					Environment: r.composeContainerEnvironment(env),
				},
			},
		},
	}
	data, err := yaml.Marshal(project)
	s.Require().NoError(err)
	path := filepath.Join(s.T().TempDir(), "compose.yaml")
	s.Require().NoError(os.WriteFile(path, data, 0o600))
	loaded, err := compose.LoadProject(s.T().Context(), compose.ProjectLoadOptions{
		Files:   []string{path},
		WSLgEnv: r.wslgSnapshot.Environment(),
	})
	s.Require().NoError(err)
	s.Equal(env["DISPLAY"], *loaded.Services["dev"].Environment["DISPLAY"])
	s.Equal(":0$literal$$dollars", env["DISPLAY"], "do not mutate merged configuration")
}

func (s *WSLgSuite) TestLocalAuthorizationOffAndUnsupported() {
	s.T().Setenv(pkgconfig.EnvHome, s.T().TempDir())
	s.T().Setenv(pkgconfig.EnvConfig, "")
	s.T().Setenv(wslg.Display, "ordinary-user-value")
	r := newTestRunner(&mockDriver{})
	r.workspaceConfig.Workspace = &provider.Workspace{ID: wslgTestContext, Context: wslgTestContext}
	cfg, err := pkgconfig.LoadConfig(wslgTestContext, "")
	s.Require().NoError(err)
	s.Require().NoError(r.prepareWSLg(context.Background(), provider.CLIOptions{}))
	s.Nil(r.wslgSnapshot)
	raw := &config.DevContainerConfig{}
	raw.Image = "${localEnv:DEVSY_WSLG_DISPLAY}"
	parsed, _, err := r.substitute(provider.CLIOptions{}, raw)
	s.Require().NoError(err)
	s.Equal("ordinary-user-value", parsed.Config.Image)
	cfg.Current().Options[pkgconfig.ContextOptionWSLgEnabled] = pkgconfig.OptionValue{
		Value: pkgconfig.BoolTrue,
	}
	s.Require().NoError(pkgconfig.SaveConfig(cfg))
	// The resolved mock driver is unsupported on every OS. The owner opt-in
	// must fail before attempting any WSL command or colliding with process env.
	s.ErrorIs(r.prepareWSLg(context.Background(), provider.CLIOptions{}), wslg.ErrUnsupported)
}

func (s *WSLgSuite) TestReplayRejectsTrailingAndUnknownData() {
	for _, value := range []string{`{"version":1,"extra":"ignored"}`, `{"version":2} trailing`, string([]byte{0xff})} {
		s.Error(decodeWSLgMetadata(value, &composeInvocation{}))
	}
}

func (s *WSLgSuite) snapshot(display string) *wslg.Snapshot {
	snap, err := wslg.NewSnapshot(
		wslg.Target{Distro: "Ubuntu", User: "alice"},
		map[string]string{wslg.Display: display, wslg.RuntimeDir: ""},
	)
	s.Require().NoError(err)
	return snap
}

func wslgSubstitutionKey(key string) string {
	if runtime.GOOS == goosWindows {
		return strings.ToLower(key)
	}
	return key
}
