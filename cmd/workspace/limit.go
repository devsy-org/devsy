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
	"github.com/devsy-org/devsy/internal/secrets"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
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
		Short: "Limit what a workspace can reach and keep API keys out of it (experimental)",
		Long: "Limit a running workspace to the hosts you allow, and let it use API keys " +
			"that it cannot read. Without flags, show the current limit and what it refused.",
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
	switch {
	case cmd.off:
		return cmd.remove(ctx, target)
	case setting:
		return cmd.apply(ctx, target)
	default:
		return cmd.show(ctx, out, target)
	}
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
	routes, err := netlimit.Routes(keys, keyReader(target))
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

func (cmd *LimitCmd) apply(ctx context.Context, target limitTarget) error {
	state, routes, err := cmd.wanted(target)
	if err != nil {
		return err
	}
	found, err := workspace2.FindLimitable(ctx, target.config, target.client)
	if err != nil {
		return err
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
	if err := enforce(ctx, target, found.Docker, request); err != nil {
		return err
	}
	log.Infof("workspace %s is limited to %s", target.client.Workspace(), describeLimit(state))
	return nil
}

func enforce(
	ctx context.Context,
	target limitTarget,
	docker netlimit.Docker,
	request netlimit.Request,
) error {
	contextName, id := target.client.Context(), target.client.Workspace()
	if err := request.State.Save(contextName, id); err != nil {
		return err
	}
	if err := netlimit.Apply(ctx, docker, request); err != nil {
		if target.state == nil {
			return errors.Join(err, netlimit.Forget(contextName, id))
		}
		return err
	}
	return request.State.Save(contextName, id)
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

func keyReader(target limitTarget) func(netlimit.Key) (string, error) {
	return func(key netlimit.Key) (string, error) {
		if key.Secret == "" {
			if value := os.Getenv(key.Variable()); value != "" {
				return value, nil
			}
		}
		store, err := secrets.NewSecretStoreForConfig(target.config, secretstore.Options())
		if err != nil {
			return "", err
		}
		name := key.Secret
		if name == "" {
			name = key.Variable()
		}
		value, err := store.Get(target.client.Context(), name)
		if err != nil {
			return "", fmt.Errorf(
				"set %s, or save it with 'devsy secret set %s': %w", key.Variable(), name, err)
		}
		return value, nil
	}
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
	contextName, id := target.client.Context(), target.client.Workspace()
	if target.state == nil {
		log.Infof("workspace %s has no limit", id)
		return nil
	}
	found, err := workspace2.FindLimitable(ctx, target.config, target.client)
	if err != nil {
		return fmt.Errorf("start the workspace to remove its limit: %w", err)
	}
	if err := netlimit.Unset(ctx, found.Docker, found.Container); err != nil {
		return err
	}
	if err := netlimit.Lift(ctx, found.Docker, target.state, found.Container); err != nil {
		return err
	}
	if err := netlimit.Forget(contextName, id); err != nil {
		return err
	}
	log.Infof("workspace %s is no longer limited", id)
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
		report, err := netlimit.Inspect(ctx, netlimit.CLI{Path: state.Docker}, state)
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
