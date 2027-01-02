package cmdinternal

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"

	"github.com/devsy-org/devsy/internal/pool/probe"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var ErrEgressProbeArgs = errors.New(
	"expected only --proxy with a private IP address and nonzero port",
)

func NewEgressProbeCmd() *cobra.Command {
	return newEgressProbeCmd(probe.RunDialer)
}

func newEgressProbeCmd(run func(context.Context, probe.Config) probe.Report) *cobra.Command {
	var proxy string
	var isolated bool
	cmd := &cobra.Command{
		Use:               probe.CommandName,
		Short:             "Check pool workspace egress",
		Hidden:            true,
		SilenceUsage:      true,
		SilenceErrors:     true,
		Annotations:       telemetry.NoTelemetryAnnotation(),
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
		Args:              egressProbeArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			addr, err := netip.ParseAddrPort(proxy)
			if err != nil || !probe.ValidProxy(addr) {
				return ErrEgressProbeArgs
			}
			return json.NewEncoder(cmd.OutOrStdout()).
				Encode(run(cmd.Context(), probe.Config{Proxy: addr, Isolated: isolated}))
		},
	}
	cmd.SetFlagErrorFunc(func(*cobra.Command, error) error { return ErrEgressProbeArgs })
	cmd.Flags().StringVar(&proxy, "proxy", "", "private sidecar proxy address")
	cmd.Flags().BoolVar(&isolated, "isolated", false, "check a closed sidecar port, not Docker DNS")
	return cmd
}

func egressProbeArgs(cmd *cobra.Command, args []string) error {
	var inheritedFlagChanged bool
	// Cobra parses the merged flags, not the inherited flag set itself.
	cmd.InheritedFlags().VisitAll(func(flag *pflag.Flag) {
		inheritedFlagChanged = inheritedFlagChanged || flag.Changed
	})
	if len(args) != 0 || inheritedFlagChanged {
		return ErrEgressProbeArgs
	}
	return nil
}
