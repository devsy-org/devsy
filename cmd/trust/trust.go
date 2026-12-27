package trust

import (
	"fmt"
	"os"

	"github.com/devsy-org/devsy/internal/trust"
	"github.com/spf13/cobra"
)

func NewTrustCmd() *cobra.Command {
	trustCmd := &cobra.Command{
		Use:   "trust",
		Short: "Manage the sources that may run commands and use files on this computer",
		Long: "Before a dev container from an unknown repository or folder gets access to this " +
			"computer, Devsy asks you to trust it. These commands show and change what you trust.",
	}
	trustCmd.AddCommand(newListCmd(), newAddCmd(), newRemoveCmd())
	return trustCmd
}

func newListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List trusted sources",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			store, err := trust.Open()
			if err != nil {
				return err
			}
			sources, err := store.List()
			if err != nil {
				return err
			}
			for _, source := range sources {
				_, _ = fmt.Fprintln(c.OutOrStdout(), source)
			}
			return nil
		},
	}
}

func newAddCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "add <repository-or-folder>",
		Short: "Trust a repository or folder",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			store, err := trust.Open()
			if err != nil {
				return err
			}
			key := trust.KeyFor(args[0])
			if err := store.AddExplicit(key); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(os.Stderr, "Trusted %s\n", key)
			return nil
		},
	}
}

func newRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "remove <repository-or-folder>",
		Aliases: []string{"rm"},
		Short:   "Stop trusting a repository or folder",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			store, err := trust.Open()
			if err != nil {
				return err
			}
			key := trust.KeyFor(args[0])
			removed, err := store.Remove(key)
			if err != nil {
				return err
			}
			if !removed {
				return fmt.Errorf("%s is not in the trusted list", key)
			}
			_, _ = fmt.Fprintf(os.Stderr, "Removed %s\n", key)
			return nil
		},
	}
}
