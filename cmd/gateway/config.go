package gateway

import (
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/spf13/cobra"
)

type configCmd struct{ base }

func newConfigCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	c := &configCmd{base{globalFlags}}

	return &cobra.Command{
		Use:   "config GRANT_ID",
		Short: "Print the ssh config a client needs for one grant",
		Long: `Print the ~/.ssh/config block, the known-hosts line and the host key
fingerprint for one grant. Nothing is written to any other machine. The block
turns on strict host key checking and keeps agent forwarding off. Connecting
starts the workspace's existing container if it is stopped.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return c.run(cobraCmd, args[0])
		},
	}
}

// ClientConfig is the stable output form of `gateway config`.
type ClientConfig struct {
	GrantID       string `json:"grantId"`
	Host          string `json:"host"`
	Port          string `json:"port"`
	User          string `json:"user"`
	HostKeyAlias  string `json:"hostKeyAlias"`
	HostKeyLine   string `json:"hostKeyLine"`
	Fingerprint   string `json:"hostKeyFingerprint"`
	ClientKey     string `json:"clientKeyFingerprint"`
	SSHConfig     string `json:"sshConfig"`
	KnownHostLine string `json:"knownHostsLine"`
	Note          string `json:"note,omitempty"`
}

func (c *configCmd) run(cmd *cobra.Command, grantID string) error {
	ctl, err := c.controller()
	if err != nil {
		return err
	}
	p, err := ctl.Store.Load()
	if err != nil {
		return err
	}
	g, ok := p.FindGrant(grantID)
	if !ok || g.Revoked {
		return fmt.Errorf("grant %q not found or revoked", grantID)
	}
	hostKey, err := ctl.Store.HostKeyInfo()
	if err != nil {
		return err
	}
	cfg, err := buildClientConfig(p, g, hostKey)
	if err != nil {
		return err
	}

	return c.render(cmd, cfg, func(w io.Writer) { printClientConfig(w, cfg) })
}

// buildClientConfig assembles the client-side snippet. It names the client
// identity file as a placeholder: a host-local path would be wrong on the
// client machine.
func buildClientConfig(
	p *gateway.Policy,
	g gateway.Grant,
	hostKey gateway.HostKeyInfo,
) (ClientConfig, error) {
	ep, err := endpoint(p)
	if err != nil {
		return ClientConfig{}, err
	}
	host, port, note := ep.host, ep.port, ep.note
	alias := "devsy-gateway-" + p.Gateway.ID
	cfg := ClientConfig{
		GrantID: g.ID, Host: host, Port: port, User: g.ID, HostKeyAlias: alias,
		HostKeyLine: hostKey.Line, Fingerprint: hostKey.Fingerprint, ClientKey: g.Fingerprint,
		KnownHostLine: alias + " " + hostKey.Line, Note: note,
	}
	cfg.SSHConfig = sshConfigBlock(g, cfg)

	return cfg, nil
}

type clientEndpoint struct {
	host string
	port string
	note string
}

// endpoint picks the host clients dial. A wildcard bind needs an explicit
// advertised host; a loopback bind is reachable from this machine only.
func endpoint(p *gateway.Policy) (clientEndpoint, error) {
	listenHost, port := gateway.HostPort(p.Gateway.ListenAddress)
	if p.Gateway.AdvertisedHost != "" {
		return clientEndpoint{host: p.Gateway.AdvertisedHost, port: port}, nil
	}
	if ip, err := netip.ParseAddr(listenHost); err == nil && ip.IsUnspecified() {
		return clientEndpoint{}, errors.New(
			"the gateway listens on all interfaces; set the host clients use with " +
				"`devsy gateway configure --advertise-host HOST`")
	}
	ep := clientEndpoint{host: listenHost, port: port}
	if gateway.IsLoopbackListen(p.Gateway.ListenAddress) {
		ep.note = "The gateway listens on loopback, so this works from this machine only."
	}

	return ep, nil
}

// hostAlias is unique per grant. The same workspace name can be granted in two
// contexts, and OpenSSH uses the first matching Host block, so a name-only
// alias would send the second grant to the wrong workspace.
func hostAlias(g gateway.Grant) string {
	name := slug(g.WorkspaceID)
	if name == "" {
		name = slug(g.Label)
	}
	if name == "" {
		return g.ID
	}

	return name + "-" + g.ID
}

func sshConfigBlock(g gateway.Grant, cfg ClientConfig) string {
	alias := hostAlias(g)
	lines := []string{
		"Host " + alias,
		"  HostName " + hostForConfig(cfg.Host),
		"  Port " + cfg.Port,
		"  User " + cfg.User,
		"  IdentityFile ~/.ssh/YOUR_PRIVATE_KEY",
		"  IdentitiesOnly yes",
		"  HostKeyAlias " + cfg.HostKeyAlias,
		"  UserKnownHostsFile ~/.ssh/devsy-gateway-known-hosts",
		"  StrictHostKeyChecking yes",
		"  ForwardAgent no",
	}

	return strings.Join(lines, "\n") + "\n"
}

func hostForConfig(host string) string {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.String()
	}

	return host
}

func printClientConfig(w io.Writer, c ClientConfig) {
	_, _ = fmt.Fprintf(w, "# Add to ~/.ssh/config on the client machine.\n")
	_, _ = fmt.Fprintf(w, "# Replace YOUR_PRIVATE_KEY with the private key for %s.\n", c.ClientKey)
	_, _ = fmt.Fprintf(
		w,
		"# Connecting starts the workspace's existing container if it is stopped.\n",
	)
	_, _ = fmt.Fprint(w, c.SSHConfig)
	_, _ = fmt.Fprintf(w, "\n# Add to ~/.ssh/devsy-gateway-known-hosts on the client machine:\n")
	_, _ = fmt.Fprintln(w, c.KnownHostLine)
	_, _ = fmt.Fprintf(w, "\n# Host key fingerprint: %s\n", c.Fingerprint)
	if c.Note != "" {
		_, _ = fmt.Fprintf(w, "# %s\n", c.Note)
	}
}
