package gateway

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/spf13/cobra"
)

type startCmd struct {
	base

	timeout time.Duration
}

func newStartCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	c := &startCmd{base: base{globalFlags}}
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Enable the gateway and start its background worker",
		Long: `Enable the gateway and start the background worker that owns the listener.
The command returns after the worker itself reports that it is listening. It is
safe to repeat. The worker keeps running until "devsy gateway stop"; no login
service, firewall rule or router mapping is installed.`,
		Args: cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error { return c.run(cobraCmd) },
	}
	cliflags.Add(cmd, cliflags.Duration(&c.timeout, names.Timeout, 20*time.Second,
		"How long to wait for the worker to report ready"))

	return cmd
}

func (c *startCmd) run(cmd *cobra.Command) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	ctl, err := c.controller()
	if err != nil {
		return err
	}
	info, err := ctl.Start(cmd.Context(), gateway.StartOptions{
		Executable: exe,
		Args:       c.serveArgs(),
		Env:        os.Environ(),
		Timeout:    c.timeout,
	})
	if err != nil {
		return err
	}

	return c.render(cmd, workerView(info), func(w io.Writer) {
		_, _ = fmt.Fprintf(w, "Gateway listening on %s (policy generation %d).\n",
			info.ListenAddress, info.AppliedGeneration)
	})
}

// serveArgs is the worker command line. The home override travels with it so
// separate Devsy homes keep separate workers.
func (c *startCmd) serveArgs() []string {
	args := []string{"gateway", serveName}
	if c.DevsyHome != "" {
		args = append(args, names.FlagValue(names.Home, c.DevsyHome))
	}

	return args
}
