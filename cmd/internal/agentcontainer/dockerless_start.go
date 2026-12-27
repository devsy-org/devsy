package agentcontainer

import (
	"github.com/devsy-org/devsy/internal/agent"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/spf13/cobra"
)

// NewDockerlessStartCmd starts the image that was built inside this container.
func NewDockerlessStartCmd() *cobra.Command {
	var user string
	startCmd := &cobra.Command{
		Use:   "dockerless-start",
		Short: "Starts a command in the image built inside this container",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return agent.StartDockerlessImage(agent.DefaultImageConfigPath, user, args)
		},
	}
	cliflags.Add(startCmd, cliflags.String(&user, names.User, "", "The user to run the command as"))
	return startCmd
}
