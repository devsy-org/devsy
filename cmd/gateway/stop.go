package gateway

import (
	"fmt"
	"io"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/spf13/cobra"
)

type stopCmd struct {
	base

	timeout time.Duration
}

func newStopCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	c := &stopCmd{base: base{globalFlags}}
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Disable the gateway, close every connection and stop the worker",
		Long: `Save enabled=false, stop accepting, close every live connection and stop the
worker. Grants and per-workspace choices are kept; "devsy gateway start" turns
it back on. Safe to repeat.`,
		Args: cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error { return c.run(cobraCmd) },
	}
	cliflags.Add(cmd, cliflags.Duration(&c.timeout, names.Timeout, 10*time.Second,
		"How long to wait for the worker to exit before ending it"))

	return cmd
}

// StopResult is the stable output form of `gateway stop`.
type StopResult struct {
	Stopped bool `json:"stopped"`
}

func (c *stopCmd) run(cmd *cobra.Command) error {
	ctl, err := c.controller()
	if err != nil {
		return err
	}
	if err := ctl.Stop(cmd.Context(), c.timeout); err != nil {
		return err
	}

	return c.render(cmd, StopResult{Stopped: true}, func(w io.Writer) {
		_, _ = fmt.Fprintln(
			w,
			"Gateway stopped. Grants are kept; run `devsy gateway start` to turn it on again.",
		)
	})
}
