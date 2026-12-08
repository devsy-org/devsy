package gateway

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/internal/gateway/connector"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

// serveName is the worker subcommand; start launches it by this name.
const serveName = "serve"

type serveCmd struct{ base }

func newServeCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	c := &serveCmd{base{globalFlags}}

	return &cobra.Command{
		Use:   serveName,
		Short: "Run the gateway worker in the foreground",
		Long: `Run the gateway worker in the foreground, for an owner-managed service such as
systemd. It reloads the saved policy before it listens and exits when the
gateway is disabled or the process is signalled. The gateway must be enabled
first; "devsy gateway start" does that and runs this command in the background.`,
		Args: cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error { return c.run(cobraCmd.Context()) },
	}
}

func (c *serveCmd) run(parent context.Context) error {
	store, err := gateway.OpenDefault()
	if err != nil {
		return err
	}
	worker, err := gateway.NewWorker(gateway.WorkerOptions{
		Store:    store,
		Backend:  connector.New(),
		Resolver: workspace.UIDResolver{},
	})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()

	return worker.Run(ctx)
}
