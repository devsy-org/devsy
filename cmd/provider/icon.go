package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/spf13/cobra"
)

const (
	iconThemeLight = "light"
	iconThemeDark  = "dark"
)

// IconCmd holds the icon cmd flags.
type IconCmd struct {
	*flags.GlobalFlags

	Theme string
}

// NewIconCmd creates a new command.
func NewIconCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &IconCmd{
		GlobalFlags: flags,
	}
	iconCmd := &cobra.Command{
		Use:   "icon [name]",
		Short: "Print a provider's cached icon as JSON",
		Long: "Print a provider's cached icon as JSON.\n\n" +
			"The output is {revision, mimeType, dataBase64} for an image, or " +
			"{revision, missing: true} when the provider has no usable image for the " +
			"theme. It never uses the network.",
		Args:        cobra.ExactArgs(1),
		Annotations: telemetry.SkipInUIAnnotation(),
		RunE: func(_ *cobra.Command, args []string) error {
			if cmd.Context != "" {
				if err := config.ValidateContextPathName(cmd.Context); err != nil {
					return fmt.Errorf("invalid provider icon context: %w", err)
				}
			}
			devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
			if err != nil {
				return err
			}

			return cmd.Run(devsyConfig, args[0], os.Stdout)
		},
	}

	cliflags.Add(
		iconCmd,
		cliflags.String(&cmd.Theme, names.Theme, iconThemeLight, "Icon variant: light or dark"),
	)

	return iconCmd
}

// Run prints the cached icon of the installed provider for the selected theme.
func (cmd *IconCmd) Run(devsyConfig *config.Config, providerName string, out io.Writer) error {
	if err := cmd.validate(devsyConfig.DefaultContext, providerName); err != nil {
		return err
	}

	providerConfig, err := provider.LoadProviderConfig(devsyConfig.DefaultContext, providerName)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("provider with name %s not found", providerName)
	}
	if err != nil {
		return fmt.Errorf("load provider %s: %w", providerName, err)
	}

	result, err := provider.ReadProviderIcon(devsyConfig.DefaultContext, providerConfig, cmd.Theme)
	if err != nil {
		return fmt.Errorf("read icon of provider %s: %w", providerName, err)
	}

	return json.NewEncoder(out).Encode(result)
}

func (cmd *IconCmd) validate(defaultContext, providerName string) error {
	if err := config.ValidateContextPathName(defaultContext); err != nil {
		return fmt.Errorf("invalid provider icon context: %w", err)
	}
	if err := validateProviderName(providerName); err != nil {
		return err
	}
	if cmd.Theme != iconThemeLight && cmd.Theme != iconThemeDark {
		return fmt.Errorf("unexpected theme %q, choose light or dark", cmd.Theme)
	}
	// The icon is a data contract for machine consumers, but an invalid
	// format must still fail like it does for every other command.
	if _, err := output.ResolveMode(cmd.ResultFormat); err != nil {
		return err
	}
	return nil
}
