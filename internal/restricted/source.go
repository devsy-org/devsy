package restricted

import (
	"errors"
	"path/filepath"

	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/secrets"
)

func CheckSource(source, devContainerPath, devContainerID string) error {
	if err := checkExtends(source, devContainerPath); err != nil {
		return err
	}
	_, found, err := secrets.LoadProjectConfigFromRootWithOptions(
		source, devContainerPath, devContainerID)
	if err != nil {
		return err
	}
	if found {
		return errors.New("the repository asks for secrets from your machine, " +
			"which needs the repository to be trusted")
	}
	return nil
}

func checkExtends(source, chosen string) error {
	profiles, err := filepath.Glob(filepath.Join(source, ".devcontainer", "*", "devcontainer.json"))
	if err != nil {
		return err
	}
	candidates := []string{chosen, ".devcontainer/devcontainer.json", ".devcontainer.json"}
	for _, profile := range profiles {
		relative, err := filepath.Rel(source, profile)
		if err != nil {
			return err
		}
		candidates = append(candidates, relative)
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if err := config.CheckExtendsContained(source, candidate); err != nil {
			return err
		}
	}
	return nil
}

func WithholdCredentials(devsyConfig *pkgconfig.Config) {
	current := devsyConfig.Current()
	if current.Options == nil {
		current.Options = map[string]pkgconfig.OptionValue{}
	}
	for _, option := range []string{
		pkgconfig.ContextOptionSSHAgentForwarding,
		pkgconfig.ContextOptionSSHAddPrivateKeys,
		pkgconfig.ContextOptionGPGAgentForwarding,
		pkgconfig.ContextOptionGitSSHSignatureForwarding,
		pkgconfig.ContextOptionSSHInjectDockerCredentials,
		pkgconfig.ContextOptionSSHInjectGitCredentials,
		pkgconfig.ContextOptionGitHubCLIForwarding,
	} {
		current.Options[option] = pkgconfig.OptionValue{
			Value: pkgconfig.BoolFalse, UserProvided: true,
		}
	}
	for _, option := range []string{
		pkgconfig.ContextOptionDotfilesURL,
		pkgconfig.ContextOptionDotfilesScript,
	} {
		current.Options[option] = pkgconfig.OptionValue{UserProvided: true}
	}
}
