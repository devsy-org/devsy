package config

import (
	"strings"

	"github.com/devsy-org/devsy/pkg/types"
)

const (
	ContextOptionSSHAddPrivateKeys         = "SSH_ADD_PRIVATE_KEYS"
	ContextOptionGPGAgentForwarding        = "GPG_AGENT_FORWARDING"
	ContextOptionGitSSHSignatureForwarding = "GIT_SSH_SIGNATURE_FORWARDING"
	//nolint:gosec // option name, not a credential
	ContextOptionSSHInjectDockerCredentials = "SSH_INJECT_DOCKER_CREDENTIALS"
	//nolint:gosec // option name, not a credential
	ContextOptionSSHInjectGitCredentials  = "SSH_INJECT_GIT_CREDENTIALS"
	ContextOptionGitHubCLIForwarding      = "SSH_INJECT_GITHUB_CREDENTIALS"
	ContextOptionExitAfterTimeout         = "EXIT_AFTER_TIMEOUT"
	ContextOptionTelemetry                = "TELEMETRY"
	ContextOptionAgentURL                 = "AGENT_URL"
	ContextOptionDotfilesURL              = "DOTFILES_URL"
	ContextOptionDotfilesScript           = "DOTFILES_SCRIPT"
	ContextOptionDotfilesSubmodules       = "DOTFILES_SUBMODULES"
	ContextOptionSSHAgentForwarding       = "SSH_AGENT_FORWARDING"
	ContextOptionSSHConfigPath            = "SSH_CONFIG_PATH"
	ContextOptionSSHConfigIncludePath     = "SSH_CONFIG_INCLUDE_PATH"
	ContextOptionWorkspaceTrust           = "WORKSPACE_TRUST"
	ContextOptionAgentInjectTimeout       = "AGENT_INJECT_TIMEOUT"
	ContextOptionRegistryCache            = "REGISTRY_CACHE"
	ContextOptionSSHStrictHostKeyChecking = "SSH_STRICT_HOST_KEY_CHECKING"
	ContextOptionSSHTunnelMode            = "SSH_TUNNEL_MODE"
	ContextOptionSecretsBackend           = "SECRETS_BACKEND"
	ContextOptionSnapshotRegistry         = "SNAPSHOT_REGISTRY"
	ContextOptionLogLevel                 = "LOG_LEVEL"
	ContextOptionWSLgEnabled              = "WSLG_ENABLED"
	ContextOptionWSLgDistro               = "WSLG_DISTRO"
	ContextOptionWSLgUser                 = "WSLG_USER"
)

var HostCredentialOptions = []string{
	ContextOptionSSHAddPrivateKeys,
	ContextOptionGPGAgentForwarding,
	ContextOptionGitSSHSignatureForwarding,
	ContextOptionSSHInjectDockerCredentials,
	ContextOptionSSHInjectGitCredentials,
	ContextOptionGitHubCLIForwarding,
	ContextOptionSSHAgentForwarding,
}

var ContextOptions = []ContextOption{
	{
		Name:        ContextOptionGitHubCLIForwarding,
		Description: "Specifies if Devsy should forward host GitHub CLI authentication into the workspace",
		Default:     BoolFalse,
		Enum:        []string{BoolTrue, BoolFalse},
	},
	{
		Name: ContextOptionWorkspaceTrust,
		Description: "Specifies what happens before an unknown repository gets access to this computer: " +
			"ask stops until you trust it, always never asks",
		Enum: []string{"ask", "always"},
	},
	{
		Name:        ContextOptionWSLgEnabled,
		Description: "Discover WSLg display values for local Windows Docker workspaces (experimental)",
		Default:     BoolFalse,
		Enum:        []string{BoolTrue, BoolFalse},
	},
	{
		Name:        ContextOptionWSLgDistro,
		Description: "Exact WSL2 distribution containing the Docker daemon and WSLg session",
	},
	{
		Name:        ContextOptionWSLgUser,
		Description: "Non-root WSL user whose display values should be discovered",
	},
	{
		Name:        ContextOptionSSHAddPrivateKeys,
		Description: "Specifies if Devsy should automatically add ssh-keys to the ssh-agent",
		Default:     BoolTrue,
		Enum:        []string{BoolTrue, BoolFalse},
	},
	{
		Name:        ContextOptionExitAfterTimeout,
		Description: "Specifies if Devsy should exit the process after the browser has been idle for a minute",
		Default:     BoolTrue,
		Enum:        []string{BoolTrue, BoolFalse},
	},
	{
		Name: ContextOptionGPGAgentForwarding,
		Description: "Specifies if Devsy should do gpg-agent forwarding by default for ssh. " +
			"Off by default because it lets processes in the workspace use your host GPG keys",
		Default: BoolFalse,
		Enum:    []string{BoolTrue, BoolFalse},
	},
	{
		Name: ContextOptionGitSSHSignatureForwarding,
		Description: "Specifies if Devsy should automatically detect ssh signature git setting " +
			"and inject ssh signature helper",
		Default: BoolTrue,
		Enum:    []string{BoolTrue, BoolFalse},
	},
	{
		Name:        ContextOptionSSHInjectDockerCredentials,
		Description: "Specifies if Devsy should inject docker credentials into the workspace",
		Default:     BoolTrue,
		Enum:        []string{BoolTrue, BoolFalse},
	},
	{
		Name:        ContextOptionSSHInjectGitCredentials,
		Description: "Specifies if Devsy should inject git credentials into the workspace",
		Default:     BoolTrue,
		Enum:        []string{BoolTrue, BoolFalse},
	},
	{
		Name:        ContextOptionSSHAgentForwarding,
		Description: "Specifies if Devsy should do agent forwarding by default into the workspace",
		Default:     BoolTrue,
		Enum:        []string{BoolTrue, BoolFalse},
	},
	{
		Name:        ContextOptionTelemetry,
		Description: "Specifies if Devsy should send telemetry information",
		Default:     BoolTrue,
		Enum:        []string{BoolTrue, BoolFalse},
	},
	{
		Name:        ContextOptionAgentURL,
		Description: "Specifies the agent url to use for Devsy",
	},
	{
		Name:        ContextOptionDotfilesURL,
		Description: "Specifies the dotfiles repo url to use for Devsy",
	},
	{
		Name:        ContextOptionDotfilesScript,
		Description: "Specifies the script to run after cloning dotfiles repo to install them",
	},
	{
		Name:        ContextOptionDotfilesSubmodules,
		Description: "Clone dotfiles submodules recursively",
		Default:     BoolFalse,
		Enum:        []string{BoolTrue, BoolFalse},
	},
	{
		Name:        ContextOptionSSHConfigPath,
		Description: "Specifies the path where the ssh config should be written to",
	},
	{
		Name: ContextOptionSSHConfigIncludePath,
		Description: "Specifies an alternate path where Devsy host entries should be written. " +
			"Use this when your main SSH config is read-only (e.g., managed by Nix). " +
			"Your main SSH config should have an Include directive pointing to this file.",
	},
	{
		Name:        ContextOptionAgentInjectTimeout,
		Description: "Specifies the timeout to inject the agent",
		Default:     "20",
	},
	{
		Name:        ContextOptionRegistryCache,
		Description: "Specifies the registry to use as a build cache, e.g. gcr.io/my-project/my-dev-env",
		Default:     "",
	},
	{
		Name:        ContextOptionSSHStrictHostKeyChecking,
		Description: "Enables strict ssh host key checking for all operations",
		Default:     BoolFalse,
		Enum:        []string{BoolTrue, BoolFalse},
	},
	{
		Name:        ContextOptionSSHTunnelMode,
		Description: "Use a local TCP tunnel instead of ProxyCommand for SSH connections",
		Default:     BoolFalse,
		Enum:        []string{BoolTrue, BoolFalse},
	},
	{
		Name: ContextOptionSecretsBackend,
		Description: "Where secret values are stored: 'keyring' (OS keyring), " +
			"'file' (age-encrypted file), or 'auto' (keyring when available, else file)",
		Default: "auto",
		Enum:    []string{"auto", "keyring", "file"},
	},
	{
		Name:        ContextOptionSnapshotRegistry,
		Description: "Specifies the default registry to push/pull workspace snapshots to, e.g. ghcr.io/acme/snapshots",
		Default:     "",
	},
	{
		Name:        ContextOptionLogLevel,
		Description: "Default log level for Devsy commands (error, warn, info, debug, or trace)",
		Default:     "warn",
		Enum:        []string{"error", "warn", "info", "debug", "trace"},
	},
}

func MergeContextOptions(contextConfig *ContextConfig, environ []string) {
	envVars := map[string]string{}
	for _, v := range environ {
		t := strings.SplitN(v, "=", 2)
		if len(t) != 2 {
			continue
		}
		envVars[t[0]] = t[1]
	}

	for _, o := range ContextOptions {
		// look up in env
		envVal, ok := envVars[o.Name]
		if !ok {
			continue
		}
		// look up in current context options, skip if already exists
		if _, ok := contextConfig.Options[o.Name]; ok {
			continue
		}
		contextConfig.Options[o.Name] = OptionValue{
			Value:        envVal,
			UserProvided: true,
			Filled:       &[]types.Time{types.Now()}[0],
		}
	}
}
