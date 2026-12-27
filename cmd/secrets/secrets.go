package secrets

import (
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/internal/secretstore"
	"github.com/devsy-org/devsy/internal/secrets"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/spf13/cobra"
)

func NewSecretsCmd(flags *flags.GlobalFlags) *cobra.Command {
	secretsCmd := &cobra.Command{
		Use:   "secret",
		Short: "Manage secrets and external secret sources",
		Long: `Manage secrets and external secret sources used by Devsy workspaces.

Managed secret values are kept in the OS keyring (macOS Keychain,
Windows Credential Manager, or libsecret) when available, and in an
age-encrypted file otherwise. External sources such as SOPS remain owned by
their encrypted source file and are resolved only when needed.`,
	}

	secretsCmd.AddCommand(NewSetCmd(flags))
	secretsCmd.AddCommand(NewListCmd(flags))
	secretsCmd.AddCommand(NewGetCmd(flags))
	secretsCmd.AddCommand(NewDeleteCmd(flags))
	secretsCmd.AddCommand(NewAttachCmd(flags))
	secretsCmd.AddCommand(NewDetachCmd(flags))
	secretsCmd.AddCommand(NewSourceCmd(flags))
	secretsCmd.AddCommand(NewProtectionCmd(flags))
	return secretsCmd
}

func resolveContext(globalFlags *flags.GlobalFlags) (string, secrets.SecretStore, error) {
	devsyConfig, err := config.LoadConfig(globalFlags.Context, globalFlags.Provider)
	if err != nil {
		return "", nil, err
	}

	store, err := secrets.NewSecretStoreForConfig(devsyConfig, secretstore.Options())
	if err != nil {
		return "", nil, err
	}

	return devsyConfig.DefaultContext, store, nil
}
