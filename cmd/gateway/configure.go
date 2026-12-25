package gateway

import (
	"fmt"
	"io"

	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/spf13/cobra"
)

type configureCmd struct {
	base

	listen    string
	advertise string
}

func newConfigureCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	c := &configureCmd{base: base{globalFlags}}
	cmd := &cobra.Command{
		Use:   "configure",
		Short: "Set the listener address and the host name clients use",
		Long: `Set the one endpoint every grant uses. The default is 127.0.0.1:22022, which
only this machine can reach. Pick a non-loopback IP to accept other machines.
The port must be 1024-65535 and not 2222; a port in use is an error, never
moved. Changing the endpoint of a running gateway can interrupt acceptance.`,
		Args: cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error { return c.run(cobraCmd) },
	}
	cliflags.Add(
		cmd,
		cliflags.String(
			&c.listen,
			names.Listen,
			"",
			"IP:port to listen on, for example 192.168.1.20:22022",
		),
		cliflags.String(&c.advertise, names.AdvertiseHost, "",
			"Host name or IP clients connect to, for the generated ssh config"),
	)

	return cmd
}

// GatewayView is the stable output form of the listener settings.
type GatewayView struct {
	GatewayID       string `json:"gatewayId"`
	Enabled         bool   `json:"enabled"`
	ListenAddress   string `json:"listenAddress"`
	AdvertisedHost  string `json:"advertisedHost"`
	RemoteReachable bool   `json:"remoteReachable"`
	Generation      uint64 `json:"generation"`
}

func gatewayView(p *gateway.Policy) GatewayView {
	return GatewayView{
		GatewayID: p.Gateway.ID, Enabled: p.Gateway.Enabled,
		ListenAddress: p.Gateway.ListenAddress, AdvertisedHost: p.Gateway.AdvertisedHost,
		RemoteReachable: !gateway.IsLoopbackListen(p.Gateway.ListenAddress),
		Generation:      p.Gateway.Generation,
	}
}

func (c *configureCmd) run(cmd *cobra.Command) error {
	if c.listen == "" && c.advertise == "" {
		return fmt.Errorf("pass --%s or --%s", names.Listen, names.AdvertiseHost)
	}
	ctl, err := c.controller()
	if err != nil {
		return err
	}
	ctx, cancel := contextWithTimeout(cmd)
	defer cancel()
	out, err := ctl.Mutate(ctx, gateway.Mutation{
		Kind: gateway.MutConfigure, Listen: c.listen, Advertise: c.advertise,
	})
	if err != nil {
		return err
	}
	p, err := ctl.Store.Load()
	if err != nil {
		return err
	}

	return c.render(cmd, gatewayView(p), func(w io.Writer) { printGateway(w, p, out.ViaWorker) })
}

func printGateway(w io.Writer, p *gateway.Policy, viaWorker bool) {
	v := gatewayView(p)
	_, _ = fmt.Fprintf(w, "Listen address: %s\n", v.ListenAddress)
	if v.AdvertisedHost != "" {
		_, _ = fmt.Fprintf(w, "Advertised host: %s\n", v.AdvertisedHost)
	}
	if v.RemoteReachable {
		_, _ = fmt.Fprintln(w, "Reachable from: other machines that can reach this address")
	} else {
		_, _ = fmt.Fprintln(w, "Reachable from: this machine only")
	}
	if viaWorker {
		_, _ = fmt.Fprintln(
			w,
			"The running gateway applied the change; sessions may have been interrupted.",
		)
	}
}
