package cmdinternal

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"

	"github.com/devsy-org/devsy/pkg/pool/probe"
	"github.com/devsy-org/devsy/pkg/telemetry"
	"github.com/spf13/cobra"
)

var ErrEgressProbeArgs = errors.New(
	"expected only --proxy with a private IP address and nonzero port",
)

func NewEgressProbeCmd() *cobra.Command {
	return newEgressProbeCmd(probe.RunDialer)
}

func newEgressProbeCmd(run func(context.Context, probe.Config) probe.Report) *cobra.Command {
	var proxy string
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
				Encode(run(cmd.Context(), probe.Config{Proxy: addr}))
		},
	}
	cmd.SetFlagErrorFunc(func(*cobra.Command, error) error { return ErrEgressProbeArgs })
	cmd.Flags().StringVar(&proxy, "proxy", "", "private sidecar proxy address")
	return cmd
}

func egressProbeArgs(_ *cobra.Command, args []string) error {
	if len(args) != 0 {
		return ErrEgressProbeArgs
	}
	return nil
}
