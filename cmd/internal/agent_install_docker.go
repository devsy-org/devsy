package cmdinternal

import (
	"fmt"
	"os"
	"os/exec"

	"github.com/devsy-org/devsy/internal/dockerinstall"
	"github.com/spf13/cobra"
)

func NewInstallDockerCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "install-docker",
		Short: "Install Docker if it is missing",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			if path, err := exec.LookPath("docker"); err == nil {
				_, err = fmt.Fprintln(os.Stdout, path)
				return err
			}
			_, err := dockerinstall.Install(cobraCmd.Context(), os.Stderr, os.Stderr)
			return err
		},
	}
}
