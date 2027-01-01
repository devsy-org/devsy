package cmdinternal

import (
	"os/signal"
	"syscall"

	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/workspaceaddress"
	"github.com/spf13/cobra"
)

func NewAddressRouterCmd() *cobra.Command {
	var port int
	command := &cobra.Command{
		Use:   workspaceaddress.RouterCommand,
		Short: "Serves running workspaces at <workspace>.localhost",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			registry, err := workspaceaddress.Open()
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cobraCmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			router := workspaceaddress.NewRouter(registry, workspaceaddress.ConnectSSH, port)
			return router.Run(ctx)
		},
	}
	command.Flags().IntVar(&port, names.Port, workspaceaddress.DefaultPort, "Loopback port")
	return command
}
