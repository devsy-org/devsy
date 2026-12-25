package external_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/cmd"
	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/driver/drivercreate"
	"github.com/devsy-org/devsy/internal/driver/external"
	"github.com/devsy-org/devsy/internal/shorttemp"
	"github.com/devsy-org/devsy/pkg/config"
	containerconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/suite"
)

func TestMain(m *testing.M) {
	// New launches os.Executable; child invocations must use the same CLI entry
	// point as main.go rather than the fixture's substitute supervisor command.
	if len(os.Args) > 2 && os.Args[1] == "internal" && os.Args[2] == "runtime-supervisor" {
		cmd.Execute()
		return
	}
	shorttemp.Run(m)
}

const (
	noImageBackend             = "none"
	fixtureSetting             = "FIXTURE_SETTING"
	productionOperationTimeout = 30 * time.Second
)

type operationBudget struct {
	timeout time.Duration
	record  func(time.Time)
}

func (b operationBudget) call(parent context.Context, run func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(parent, b.timeout)
	defer cancel()
	if b.record != nil {
		if deadline, ok := ctx.Deadline(); ok {
			b.record(deadline)
		}
	}
	return run(ctx)
}

func callWithBudget[T any](
	parent context.Context,
	budget operationBudget,
	run func(context.Context) (T, error),
) (T, error) {
	var result T
	err := budget.call(parent, func(ctx context.Context) error {
		var err error
		result, err = run(ctx)
		return err
	})
	return result, err
}

type ProductionHostSuite struct{ suite.Suite }

func TestProductionHostSuite(t *testing.T) { suite.Run(t, new(ProductionHostSuite)) }

func (s *ProductionHostSuite) TestOperationBudgetIsolatesSequentialPhases() {
	s.runSynctest("fresh deadline after prior phase deadline expires", func(t *testing.T) {
		sharedCtx, sharedCancel := context.WithTimeout(t.Context(), productionOperationTimeout)
		defer sharedCancel()

		budget := operationBudget{timeout: productionOperationTimeout}
		captureDeadline := func(ctx context.Context) (time.Time, error) {
			deadline, ok := ctx.Deadline()
			s.Require().True(ok)
			return deadline, ctx.Err()
		}
		firstDeadline, err := callWithBudget(t.Context(), budget, captureDeadline)
		s.Require().NoError(err)
		s.Equal(time.Now().Add(productionOperationTimeout), firstDeadline)

		<-sharedCtx.Done()
		s.Require().ErrorIs(sharedCtx.Err(), context.DeadlineExceeded)
		s.Equal(firstDeadline, time.Now())

		secondDeadline, err := callWithBudget(t.Context(), budget, captureDeadline)
		s.Require().NoError(err)
		s.Equal(firstDeadline.Add(productionOperationTimeout), secondDeadline)
	})

	s.runSynctest("stalled single operation times out", func(t *testing.T) {
		budget := operationBudget{timeout: productionOperationTimeout}
		start := time.Now()
		err := budget.call(t.Context(), func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		})
		s.ErrorIs(err, context.DeadlineExceeded)
		s.Equal(productionOperationTimeout, time.Since(start))
	})

	s.runSynctest("parent cancellation interrupts active operation", func(t *testing.T) {
		parent, cancel := context.WithCancel(t.Context())
		budget := operationBudget{timeout: productionOperationTimeout}
		start := time.Now()
		err := budget.call(parent, func(ctx context.Context) error {
			cancel()
			<-ctx.Done()
			return ctx.Err()
		})
		s.ErrorIs(err, context.Canceled)
		s.Zero(time.Since(start))
	})
}

func (s *ProductionHostSuite) TestPreparedRuntimeThroughCLIHelper() {
	s.T().Setenv(config.EnvHome, s.T().TempDir())
	origin := s.T().TempDir()
	directory := filepath.Join(origin, "binaries", "runtime")
	s.Require().NoError(os.MkdirAll(directory, 0o700))
	name := "runtime space é"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	binary := filepath.Join(directory, name)
	// #nosec G204 -- Builds the checked-in runtime fixture in a private test directory.
	build := exec.CommandContext(
		s.T().Context(), "go", "build", "-o", binary, "./internal/testfixture",
	)
	output, err := build.CombinedOutput()
	s.Require().NoError(err, string(output))
	parent := s.T().Context()
	var deadlines []time.Time
	budget := operationBudget{
		timeout: productionOperationTimeout,
		record:  func(deadline time.Time) { deadlines = append(deadlines, deadline) },
	}
	// #nosec G304 -- Reads only the executable just built in the test-owned directory.
	data, err := os.ReadFile(binary)
	s.Require().NoError(err)
	checksum := sha256.Sum256(data)
	workspace := &provider.AgentWorkspaceInfo{
		Origin:    origin,
		Workspace: &provider.Workspace{ID: "factory-workspace", UID: "factory-workspace-uid"},
		Agent: provider.ProviderAgentConfig{
			Driver: provider.ExternalDriver,
			Docker: provider.ProviderDockerDriverConfig{Runtime: "docker", Elevation: "none"},
			External: provider.ProviderExternalDriverConfig{
				Binary: "RUNTIME", Args: []string{"--state-dir", s.T().TempDir()},
			},
			Binaries: map[string][]*provider.ProviderBinary{
				"RUNTIME": {{
					OS: runtime.GOOS, Arch: runtime.GOARCH, Path: name,
					Checksum: hex.EncodeToString(checksum[:]),
				}},
			},
		},
	}
	newHost := func(ctx context.Context) (*external.Host, error) {
		return external.New(ctx, workspace)
	}
	host, err := callWithBudget(parent, budget, newHost)
	s.Require().NoError(err)
	s.NotEmpty(host.Info().RuntimeName)
	s.Require().NoError(budget.call(parent, func(ctx context.Context) error {
		return host.Preflight(ctx, driver.PreflightOptions{})
	}))
	s.assertFactoryIntegration(parent, budget, workspace)
	s.assertProviderEnvironment(parent, budget, workspace)
	s.Require().GreaterOrEqual(len(deadlines), 2)
	s.True(
		deadlines[len(deadlines)-1].After(deadlines[0]),
		"provider environment Info must receive a fresh deadline rather than sharing discovery's",
	)

	workspace.Origin = filepath.Join(origin, "missing")
	_, err = callWithBudget(parent, budget, newHost)
	s.ErrorIs(err, os.ErrNotExist)
}

func (s *ProductionHostSuite) runSynctest(name string, fn func(*testing.T)) {
	s.Run(name, func() {
		parent := s.T()
		synctest.Test(parent, func(t *testing.T) {
			s.SetT(t)
			defer s.SetT(parent)
			fn(t)
		})
	})
}

func (s *ProductionHostSuite) assertProviderEnvironment(
	parent context.Context,
	budget operationBudget,
	workspace *provider.AgentWorkspaceInfo,
) {
	workspace = provider.CloneAgentWorkspaceInfo(workspace)
	workspace.Agent.External.Args = append(workspace.Agent.External.Args, "--mode", "environment")
	workspace.CLIOptions.DisableDaemon = true
	workspace.Options = map[string]config.OptionValue{
		"FIXTURE_TOKEN": {Value: "private-canary-value"},
		fixtureSetting:  {Value: "global"},
	}
	workspace.Workspace.Provider.Options = map[string]config.OptionValue{
		"FIXTURE_EMPTY": {},
		fixtureSetting:  {Value: "workspace"},
	}
	workspace.Machine = &provider.Machine{Provider: provider.MachineProviderConfig{
		Options: map[string]config.OptionValue{fixtureSetting: {Value: "machine"}},
	}}
	host, err := callWithBudget(parent, budget, func(ctx context.Context) (*external.Host, error) {
		return external.New(ctx, workspace)
	})
	s.Require().NoError(err)
	s.Equal("machine", host.Info().RuntimeVersion)
}

func (s *ProductionHostSuite) assertFactoryIntegration(
	parent context.Context,
	budget operationBudget,
	workspace *provider.AgentWorkspaceInfo,
) {
	original := workspace.Agent
	defer func() { workspace.Agent = original }()
	newBundle := func(ctx context.Context) (*drivercreate.Bundle, error) {
		return drivercreate.New(ctx, workspace)
	}
	for _, backend := range []string{"", provider.DockerDriver, noImageBackend} {
		s.Run("image backend "+backend, func() {
			workspace.Agent.External.ImageBackend = backend
			bundle, err := callWithBudget(s.T().Context(), budget, newBundle)
			s.Require().NoError(err)
			s.IsType(&external.Host{}, bundle.Runtime)
			s.Equal(backend != noImageBackend, bundle.Images != nil)
			_, runtimeImages := bundle.Runtime.(driver.ImageBackend)
			s.False(runtimeImages)
			_, reprovision := bundle.Runtime.(driver.ReprovisioningDriver)
			s.False(reprovision)
			if bundle.Images != nil {
				_, dockerBackend := bundle.Images.(driver.DockerHelperProvider)
				s.True(dockerBackend)
			}
		})
	}
	workspace.Agent.External.ImageBackend = noImageBackend
	workspace.Agent.Docker.Builder = "invalid-builder"
	bundle, err := callWithBudget(parent, budget, newBundle)
	s.Require().NoError(err)
	s.Nil(bundle.Images)
	s.assertRunnerLifecycle(parent, budget, workspace, bundle.Runtime.(driver.ImageRunner))

	workspace.Agent.External.ImageBackend = provider.DockerDriver
	_, err = callWithBudget(parent, budget, newBundle)
	s.ErrorContains(err, "external runtime image backend")
	workspace.Agent.External.ImageBackend = "unsupported"
	_, err = callWithBudget(parent, budget, newBundle)
	s.ErrorContains(err, "imageBackend must be docker or none")
}

func (s *ProductionHostSuite) assertRunnerLifecycle(
	parent context.Context,
	budget operationBudget,
	workspace *provider.AgentWorkspaceInfo,
	imageRunner driver.ImageRunner,
) {
	runner, err := callWithBudget(
		parent,
		budget,
		func(ctx context.Context) (devcontainer.Runner, error) {
			return devcontainer.NewRunner(ctx, "", "", workspace)
		},
	)
	s.Require().NoError(err)
	found, err := callWithBudget(parent, budget, runner.Find)
	s.Require().NoError(err)
	s.Nil(found)
	s.Require().NoError(budget.call(parent, func(ctx context.Context) error {
		return imageRunner.RunImageDevContainer(ctx, &driver.RunImageDevContainerParams{
			WorkspaceID: devcontainer.GetRunnerIDFromWorkspace(workspace.Workspace),
			Options: &driver.RunOptions{
				Image: "fixture",
				User:  "root",
				Env:   map[string]string{"TOKEN": "factory-secret"},
				WorkspaceMount: &containerconfig.Mount{
					Type: driver.MountTypeBind, Source: "/host/workspace", Target: "/workspace",
				},
			},
		})
	}))
	found, err = callWithBudget(parent, budget, runner.Find)
	s.Require().NoError(err)
	s.Require().NotNil(found)
	s.Equal(containerconfig.ContainerStatusRunning, found.State.Status)
	s.Equal("/workspace", found.Mounts[0].Destination)
	var stdout, stderr bytes.Buffer
	s.Require().NoError(budget.call(parent, func(ctx context.Context) error {
		return runner.Command(ctx, devcontainer.CommandParams{
			Command: "cat",
			Stdin:   bytes.NewBufferString("literal-input"),
			Stdout:  &stdout,
			Stderr:  &stderr,
		})
	}))
	s.Equal("literal-input", stdout.String())
	var logs bytes.Buffer
	s.Require().NoError(budget.call(parent, func(ctx context.Context) error {
		return runner.Logs(ctx, &logs)
	}))
	s.NotEmpty(logs.String())
	s.Require().NoError(budget.call(parent, runner.Stop))
	found, err = callWithBudget(parent, budget, runner.Find)
	s.Require().NoError(err)
	s.Equal(containerconfig.ContainerStatusExited, found.State.Status)
	s.Require().NoError(budget.call(parent, func(ctx context.Context) error {
		return runner.Delete(ctx, devcontainer.DeleteOptions{})
	}))
	found, err = callWithBudget(parent, budget, runner.Find)
	s.Require().NoError(err)
	s.Nil(found)
}
