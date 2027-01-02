package workspace

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/driver/drivercreate"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/netlimit/vm"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

const sandboxLimitDir = "limit-proxy"

type sandboxRuntime interface {
	driver.ConfineDriver
	CommandDevContainer(ctx context.Context, params *driver.CommandParams) error
}

// Sandbox is a microVM workspace that can be limited.
type Sandbox struct {
	id      string
	runtime sandboxRuntime
	proxy   vm.Host
}

// FindSandbox returns nil when the workspace does not run in a microVM on this
// computer whose provider can limit it.
func FindSandbox(ctx context.Context, client client2.BaseWorkspaceClient) (*Sandbox, error) {
	runtime, err := confinableRuntime(ctx, client)
	if err != nil || runtime == nil {
		return nil, err
	}
	workspace := client.WorkspaceConfig()
	proxy, err := limitProxy(workspace.Context, client.Workspace(), workspace.UID)
	if err != nil {
		return nil, err
	}
	return &Sandbox{
		id:      devcontainer.GetRunnerIDFromWorkspace(workspace),
		runtime: runtime,
		proxy:   proxy,
	}, nil
}

func confinableRuntime(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
) (sandboxRuntime, error) {
	full, ok := client.(client2.WorkspaceClient)
	if !ok {
		return nil, nil //nolint:nilnil // not a sandbox
	}
	_, info, err := full.AgentInfo(provider.CLIOptions{})
	if err != nil {
		return nil, err
	}
	if info.Agent.IsDockerDriver() || info.Agent.Local != config.BoolTrue {
		return nil, nil //nolint:nilnil // not a sandbox
	}
	bundle, err := agentDrivers(ctx, info)
	if err != nil {
		return nil, err
	}
	runtime, ok := bundle.Runtime.(sandboxRuntime)
	if !ok || !runtime.SupportsConfine() {
		return nil, nil //nolint:nilnil // the runtime cannot limit it
	}
	return runtime, nil
}

func agentDrivers(
	ctx context.Context,
	info *provider.AgentWorkspaceInfo,
) (*drivercreate.Bundle, error) {
	origin, err := agent.GetAgentWorkspaceDir(
		info.Agent.DataPath, info.Workspace.Context, info.Workspace.ID)
	if err != nil {
		return nil, err
	}
	info.Origin = origin
	return drivercreate.New(ctx, info)
}

func limitProxy(contextName, workspaceID, uid string) (vm.Host, error) {
	dir, err := provider.GetWorkspaceDir(contextName, workspaceID)
	if err != nil {
		return vm.Host{}, err
	}
	run, err := config.DefaultPathManager().RunDir()
	if err != nil {
		return vm.Host{}, err
	}
	return vm.Host{
		Dir:     filepath.Join(dir, sandboxLimitDir),
		Socket:  vm.SocketPath(run, uid),
		Command: vm.SelfCommand,
	}, nil
}

// StopSandboxProxy ends the proxy of a stopped microVM workspace, which holds
// its keys. The next up starts it again.
func StopSandboxProxy(ctx context.Context, client client2.BaseWorkspaceClient) error {
	limits := limitsOf(client)
	if limits == nil || !limits.Sandbox {
		return nil
	}
	proxy, err := limitProxy(client.Context(), client.Workspace(), limits.UID)
	if err != nil {
		return err
	}
	return proxy.Stop(ctx)
}

// StopLimitProxy ends the proxy of a workspace that is being deleted.
func StopLimitProxy(ctx context.Context, uid string) error {
	run, err := config.DefaultPathManager().RunDir()
	if err != nil {
		return err
	}
	return vm.Host{Socket: vm.SocketPath(run, uid)}.Shutdown(ctx)
}

// Limit starts the proxy and leaves the sandbox with no other way out. It
// restarts the sandbox unless it is already limited.
func (s *Sandbox) Limit(
	ctx context.Context,
	state *netlimit.State,
	routes []netlimit.Route,
) error {
	if err := s.proxy.Start(ctx, state.Allow, routes); err != nil {
		return err
	}
	if err := s.runtime.Confine(ctx, s.id, s.proxy.Socket, netlimit.SandboxPort); err != nil {
		return errors.Join(err, s.proxy.Stop(context.WithoutCancel(ctx)))
	}
	return s.Enter(ctx, state)
}

// Enter points a limited sandbox at the proxy. It is safe to repeat.
func (s *Sandbox) Enter(ctx context.Context, state *netlimit.State) error {
	env := netlimit.LocalEnvironment(state.Keys, netlimit.SandboxPort)
	if err := netlimit.WriteEnvironment(ctx, s.shell, env); err != nil {
		return err
	}
	forward := config.ContainerDevsyHelperLocation + " internal vsock-forward --background"
	if err := s.shell(ctx, forward, ""); err != nil {
		return fmt.Errorf("start the forwarder in the sandbox: %w", err)
	}
	return nil
}

// Lift gives the sandbox its network back.
func (s *Sandbox) Lift(ctx context.Context) error {
	if err := s.runtime.Release(ctx, s.id); err != nil {
		return err
	}
	// The network is back from here on, so what is left over is not a failure
	// to remove the limit.
	if err := netlimit.ClearEnvironment(ctx, s.shell); err != nil {
		log.Warnf("the proxy variables are still set in the workspace: %v", err)
	}
	if err := s.proxy.Stop(ctx); err != nil {
		log.Warnf("stop the network proxy: %v", err)
	}
	return nil
}

func (s *Sandbox) shell(ctx context.Context, script, input string) error {
	return s.runtime.CommandDevContainer(ctx, &driver.CommandParams{
		WorkspaceID: s.id, User: "root", Command: script, Stdin: strings.NewReader(input),
	})
}

// SandboxLimitReport says whether the proxy runs and what it refused.
func SandboxLimitReport(ctx context.Context, state *netlimit.State, contextName, id string,
) (netlimit.Report, error) {
	report := netlimit.Report{Refused: []netlimit.Refusal{}}
	proxy, err := limitProxy(contextName, id, state.UID)
	if err != nil {
		return report, err
	}
	data, err := proxy.Log()
	if err != nil {
		return report, err
	}
	report.Running, report.Refused = proxy.Running(ctx), netlimit.Refusals(data)
	return report, nil
}
