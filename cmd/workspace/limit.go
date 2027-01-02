package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/internal/secretstore"
	"github.com/devsy-org/devsy/internal/agent"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/imagebuild"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/ssh"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

type LimitCmd struct {
	*flags.GlobalFlags

	allow []string
	keys  []string
	off   bool
}

func NewLimitCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &LimitCmd{GlobalFlags: globalFlags}
	limitCmd := &cobra.Command{
		Use:   "limit <workspace>",
		Short: "Choose which hosts a workspace reaches, and hold its API keys outside it (experimental)",
		Long: "Cut a running workspace off from the network except for the hosts you allow, " +
			"and let it use API keys that it cannot read. This limits network access and keys, " +
			"not CPU, memory or disk. Without flags, show the current limit and what it refused.\n\n" +
			"Works for Docker and MicroSandbox workspaces on this computer. In MicroSandbox, " +
			"setting or removing the limit restarts the sandbox.",
		Example: "  devsy workspace limit my-app --key anthropic --allow-host registry.npmjs.org\n" +
			"  devsy workspace limit my-app\n" +
			"  devsy workspace limit my-app --off",
		Args: cobra.ExactArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.run(cobraCmd.Context(), cobraCmd.OutOrStdout(), args)
		},
		ValidArgsFunction: completion.WorkspaceCompleter(globalFlags),
	}
	cliflags.Add(limitCmd,
		cliflags.StringArray(&cmd.allow, "allow-host", nil,
			"Host the workspace may reach, as name or name:port (port 443 by default)"),
		cliflags.StringArray(&cmd.keys, "key", nil,
			"API key the workspace may use but not read: "+
				strings.Join(netlimit.Providers(), ", ")+
				"; add =name to take it from that Devsy secret"),
		cliflags.Bool(&cmd.off, "off", false, "Remove the limit"),
	)
	return limitCmd
}

type limitTarget struct {
	config *config.Config
	client client2.BaseWorkspaceClient
	state  *netlimit.State
}

func (cmd *LimitCmd) run(ctx context.Context, out io.Writer, args []string) error {
	setting := len(cmd.allow) > 0 || len(cmd.keys) > 0
	if cmd.off && setting {
		return errors.New("--off cannot be used with --allow-host or --key")
	}
	target, err := cmd.load(ctx, args)
	if err != nil {
		return err
	}
	if !cmd.off && !setting {
		return cmd.show(ctx, out, target)
	}
	return cmd.change(ctx, target)
}

func (cmd *LimitCmd) change(ctx context.Context, target limitTarget) error {
	if err := target.client.Lock(ctx); err != nil {
		return err
	}
	defer target.client.Unlock()
	var err error
	target.state, err = netlimit.Load(target.client.Context(), target.client.Workspace())
	if err != nil {
		return err
	}
	if cmd.off {
		return cmd.remove(ctx, target)
	}
	return cmd.apply(ctx, target)
}

func (cmd *LimitCmd) load(ctx context.Context, args []string) (limitTarget, error) {
	var target limitTarget
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return target, err
	}
	client, err := workspace2.Get(ctx, workspace2.GetOptions{
		DevsyConfig: devsyConfig, Args: args, Owner: cmd.Owner,
	})
	if err != nil {
		return target, err
	}
	state, err := netlimit.Load(client.Context(), client.Workspace())
	if err != nil {
		return target, err
	}
	return limitTarget{config: devsyConfig, client: client, state: state}, nil
}

func (cmd *LimitCmd) wanted(target limitTarget) (*netlimit.State, []egress.Route, error) {
	allow, err := netlimit.ParseHosts(cmd.allow)
	if err != nil {
		return nil, nil, err
	}
	keys, err := netlimit.ParseKeys(cmd.keys)
	if err != nil {
		return nil, nil, err
	}
	routes, err := netlimit.Routes(keys,
		secretstore.LimitKeys(target.config, target.client.Context()))
	if err != nil {
		return nil, nil, err
	}
	state := &netlimit.State{
		UID: target.client.WorkspaceConfig().UID, Allow: allow, Keys: keys,
	}
	if target.state != nil {
		state.Open = target.state.Open
	}
	return state, routes, nil
}

func refuseMoving(target limitTarget) error {
	dir, err := provider.GetWorkspaceDir(target.client.Context(), target.client.Workspace())
	if err != nil {
		return err
	}
	_, err = os.Stat(filepath.Join(dir, moveJournalFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("finish or undo the move of %s before limiting it", target.client.Workspace())
}

func limitable(ctx context.Context, target limitTarget) (workspace2.Limitable, error) {
	found, err := workspace2.FindLimitable(ctx, target.client)
	if err != nil || found.Running || found.Container == "" || found.Project != "" ||
		target.state == nil {
		return found, err
	}
	if _, err := found.Docker.Run(ctx, nil, "start", found.Container); err != nil {
		return found, fmt.Errorf("start the workspace: %w", err)
	}
	found.Running = true
	return found, nil
}

func (cmd *LimitCmd) apply(ctx context.Context, target limitTarget) error {
	if err := refuseMoving(target); err != nil {
		return err
	}
	state, routes, err := cmd.wanted(target)
	if err != nil {
		return err
	}
	sandbox, err := workspace2.FindSandbox(ctx, target.client)
	if err != nil {
		return err
	}
	if sandbox != nil {
		return cmd.applySandbox(ctx, target, sandboxChange{sandbox, state, routes})
	}
	found, err := limitable(ctx, target)
	if err != nil {
		return err
	}
	if !found.Running {
		return fmt.Errorf("start the workspace with 'devsy workspace up %s' first",
			target.client.Workspace())
	}
	log.Info("preparing the network proxy")
	image, err := proxyImage(ctx, found)
	if err != nil {
		return fmt.Errorf("build the network proxy: %w", err)
	}
	state.Docker = found.Docker.Path
	request := netlimit.Request{
		State: state, Container: found.Container, Image: image, Routes: routes,
	}
	if err := applyLimit(ctx, target, found, request); err != nil {
		return err
	}
	if err := setSSHAgentForwarding(target.client, "no"); err != nil {
		return fmt.Errorf("the workspace is limited, but SSH agent forwarding is still on: %w", err)
	}
	log.Infof("workspace %s is limited to %s", target.client.Workspace(), describeLimit(state))
	return nil
}

func applyLimit(
	ctx context.Context,
	target limitTarget,
	found workspace2.Limitable,
	request netlimit.Request,
) error {
	if target.state != nil && target.state.ComposeProject() != found.Project {
		return errors.New("remove the previous workspace limit before changing Compose projects")
	}
	if found.Project != "" {
		compose := workspace2.ComposeLimit(target.client, found.Docker, found.Project)
		return compose.Apply(ctx, request, target.state)
	}
	return enforce(ctx, target, found.Docker, request)
}

func enforce(
	ctx context.Context,
	target limitTarget,
	docker netlimit.Docker,
	request netlimit.Request,
) error {
	contextName, id := target.client.Context(), target.client.Workspace()
	if err := netlimit.Check(ctx, docker, request); err != nil {
		return err
	}
	if err := request.State.Save(contextName, id); err != nil {
		return err
	}
	fresh := target.state == nil
	discard := func(cause error) error {
		return errors.Join(cause,
			netlimit.Discard(context.WithoutCancel(ctx), docker, request.State),
			netlimit.Forget(contextName, id))
	}
	if err := netlimit.ReplaceProxy(ctx, docker, request); err != nil {
		if fresh {
			return discard(err)
		}
		return errors.Join(err, target.state.Save(contextName, id))
	}
	err := netlimit.Confine(ctx, docker, request.State, request.Container)
	if err == nil || !fresh {
		return err
	}
	undoErr := netlimit.Lift(context.WithoutCancel(ctx), docker, request.State, request.Container)
	if undoErr != nil {
		return errors.Join(err, fmt.Errorf(
			"the workspace is partly limited, run 'devsy workspace limit %s --off': %w",
			id, undoErr))
	}
	return discard(err)
}

func setSSHAgentForwarding(client client2.BaseWorkspaceClient, value string) error {
	workspace := client.WorkspaceConfig()
	return ssh.SetAgentForwarding(
		client.Workspace(), workspace.SSHConfigPath, workspace.SSHConfigIncludePath, value)
}

func describeLimit(state *netlimit.State) string {
	var parts []string
	for _, rule := range state.Allow {
		for _, port := range rule.Ports {
			parts = append(parts, fmt.Sprintf("%s:%d", rule.Host, port))
		}
	}
	for _, key := range state.Keys {
		parts = append(parts, "the "+key.Provider+" API")
	}
	return strings.Join(parts, ", ")
}

type proxyDocker struct{ cli netlimit.CLI }

func (d proxyDocker) Output(ctx context.Context, args ...string) ([]byte, error) {
	return d.cli.Run(ctx, nil, args...)
}

func (d proxyDocker) Stream(ctx context.Context, args ...string) error {
	out, err := d.cli.Run(ctx, nil, args...)
	log.Debugf("%s", out)
	return err
}

func proxyImage(ctx context.Context, found workspace2.Limitable) (string, error) {
	arch, err := found.Docker.Run(ctx, nil, "version", "--format", "{{.Server.Arch}}")
	if err != nil {
		return "", err
	}
	binaries, err := agent.NewWorkspaceAgentBinaryManager(found.DownloadURL)
	if err != nil {
		return "", err
	}
	binary, err := binaries.AcquireBinary(ctx, strings.TrimSpace(string(arch)))
	if err != nil {
		return "", err
	}
	defer func() { _ = binary.Close() }()

	dir, err := os.MkdirTemp("", "devsy-limit-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "agent")
	file, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(file, binary)
	if err := errors.Join(err, file.Close()); err != nil {
		return "", err
	}
	builder := imagebuild.Builder{Docker: proxyDocker{found.Docker}, Dir: dir}
	return builder.Sidecar(ctx, path)
}

func (cmd *LimitCmd) remove(ctx context.Context, target limitTarget) error {
	id := target.client.Workspace()
	if target.state == nil {
		log.Infof("workspace %s has no limit", id)
		return nil
	}
	if target.state.Sandbox {
		return cmd.removeSandbox(ctx, target)
	}
	if err := workspace2.LiftLimit(ctx, target.client, target.state); err != nil {
		return err
	}
	if target.state.ComposeProject() == "" {
		if err := forgetSingleLimit(ctx, target); err != nil {
			return err
		}
	}
	forwarding := "no"
	if target.config.ContextOptionBool(config.ContextOptionSSHAgentForwarding) {
		forwarding = "yes"
	}
	if err := setSSHAgentForwarding(target.client, forwarding); err != nil {
		log.Warnf("restore SSH agent forwarding: %v", err)
	}
	log.Infof("workspace %s is no longer limited", id)
	return nil
}

func forgetSingleLimit(ctx context.Context, target limitTarget) error {
	if err := netlimit.Forget(target.client.Context(), target.client.Workspace()); err != nil {
		return err
	}
	docker := netlimit.CLI{Path: target.state.Docker}
	if err := netlimit.RemoveNetwork(ctx, docker, target.state); err != nil {
		log.Warnf("remove the network %s: %v", target.state.Network(), err)
	}
	return nil
}

type limitView struct {
	Workspace string             `json:"workspace"`
	Limited   bool               `json:"limited"`
	Allow     []string           `json:"allow"`
	Keys      []string           `json:"keys"`
	Running   bool               `json:"proxyRunning"`
	Refused   []netlimit.Refusal `json:"refused"`
}

func (cmd *LimitCmd) show(ctx context.Context, out io.Writer, target limitTarget) error {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	view := limitView{
		Workspace: target.client.Workspace(),
		Allow:     []string{}, Keys: []string{}, Refused: []netlimit.Refusal{},
	}
	if state := target.state; state != nil {
		view.Limited = true
		for _, rule := range state.Allow {
			for _, port := range rule.Ports {
				view.Allow = append(view.Allow, fmt.Sprintf("%s:%d", rule.Host, port))
			}
		}
		for _, key := range state.Keys {
			view.Keys = append(view.Keys, key.Provider)
		}
		report, err := inspectLimit(ctx, target)
		if err != nil {
			return err
		}
		view.Running, view.Refused = report.Running, report.Refused
	}
	if mode == output.ModeJSON {
		return json.NewEncoder(out).Encode(view)
	}
	return printLimit(out, view)
}

func printLimit(out io.Writer, view limitView) error {
	if !view.Limited {
		_, err := fmt.Fprintf(out, "Workspace %s has no limit.\n", view.Workspace)
		return err
	}
	var text strings.Builder
	fmt.Fprintf(&text, "Allowed hosts: %s\n", orNone(view.Allow))
	fmt.Fprintf(&text, "Keys:          %s\n", orNone(view.Keys))
	if !view.Running {
		text.WriteString("The network proxy is not running, so nothing can be reached.\n")
	}
	if len(view.Refused) > 0 {
		text.WriteString("Refused:\n")
		for _, r := range view.Refused {
			fmt.Fprintf(&text, "  %s:%d  %d times (%s)\n", r.Host, r.Port, r.Count, r.Reason)
		}
	}
	_, err := io.WriteString(out, text.String())
	return err
}

func orNone(values []string) string {
	if len(values) == 0 {
		return "none"
	}
	return strings.Join(values, ", ")
}

func inspectLimit(
	ctx context.Context,
	target limitTarget,
) (netlimit.Report, error) {
	state := target.state
	if state.Sandbox {
		return workspace2.SandboxLimitReport(
			ctx, state, target.client.Context(), target.client.Workspace())
	}
	return netlimit.Inspect(ctx, netlimit.CLI{Path: state.Docker}, state)
}
