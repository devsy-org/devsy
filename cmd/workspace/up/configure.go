package up

import (
	"context"
	"fmt"
	"os"

	"github.com/devsy-org/devsy/internal/dotfiles"
	"github.com/devsy-org/devsy/internal/ide/opener"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
)

// configureWorkspace sets up SSH, Git, and dotfiles.
func (cmd *UpCmd) configureWorkspace(
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
	wctx *workspaceContext,
) error {
	if cmd.ConfigureSSH {
		devsyHome := ""
		if envDevsyHome, ok := os.LookupEnv(config.EnvHome); ok {
			devsyHome = envDevsyHome
		}
		setupGPGAgentForwarding := cmd.GPGAgentForwarding ||
			devsyConfig.ContextOptionBool(config.ContextOptionGPGAgentForwarding)
		sshConfigIncludePath := devsyConfig.ContextOption(config.ContextOptionSSHConfigIncludePath)
		agentForwarding := devsyConfig.ContextOptionBool(config.ContextOptionSSHAgentForwarding)

		if err := configureSSH(client, configureSSHParams{
			sshConfigPath:        cmd.SSHConfigPath,
			sshConfigIncludePath: sshConfigIncludePath,
			user:                 wctx.user,
			workdir:              wctx.workdir,
			gpgagent:             setupGPGAgentForwarding,
			agentForwarding:      agentForwarding,
			devsyHome:            devsyHome,
		}); err != nil {
			return err
		}

		log.Debug("ssh configuration completed in workspace")
	}

	// Dotfiles are now installed in-container during the lifecycle
	// (between postCreateCommand and postStartCommand). The host-side
	// SSH-based installation is only used as a fallback when the
	// container-side path was not configured.
	if cmd.DotfilesRepo == "" {
		if err := dotfiles.Setup(dotfiles.SetupParams{
			Source:       cmd.DotfilesSource,
			Script:       cmd.DotfilesScript,
			EnvFiles:     cmd.DotfilesScriptEnvFile,
			EnvKeyValues: cmd.DotfilesScriptEnv,
			Client:       client,
			DevsyConfig:  devsyConfig,
		}); err != nil {
			return err
		}
	}

	return nil
}

// openIDE opens the configured IDE and returns the IDE URL (empty for desktop
// IDEs whose URLs are OS-handler URIs, or when launch is skipped).
func (cmd *UpCmd) openIDE(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
	wctx *workspaceContext,
) (string, error) {
	if cmd.IDELaunch == opener.LaunchSkip {
		return "", nil
	}

	ideConfig := client.WorkspaceConfig().IDE
	return opener.Open(ctx, ideConfig.Name, ideConfig.Options, cmd.buildIDEParams(
		devsyConfig,
		client,
		wctx,
	))
}

func (cmd *UpCmd) buildIDEParams(
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
	wctx *workspaceContext,
) opener.IDEParams {
	setupGPGAgentForwarding := cmd.GPGAgentForwarding ||
		devsyConfig.ContextOptionBool(config.ContextOptionGPGAgentForwarding)

	return opener.IDEParams{
		GPGAgentForwarding: setupGPGAgentForwarding,
		SSHAuthSockID:      cmd.SSHAuthSockID,
		GitSSHSigningKey:   cmd.GitSSHSigningKey,
		DevsyConfig:        devsyConfig,
		Client:             client,
		User:               wctx.user,
		Result:             wctx.result,
		TunnelMode:         wctx.tunnelPort > 0,
		Launch:             cmd.IDELaunch,
	}
}

func (cmd *UpCmd) reconfigureSSHWithTunnel(
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
	wctx *workspaceContext,
) error {
	if !cmd.ConfigureSSH || wctx.tunnelPort == 0 {
		return nil
	}

	if err := checkPreferredSSHHost(client); err != nil {
		return err
	}

	path, err := devssh.ResolveSSHConfigPath(cmd.SSHConfigPath)
	if err != nil {
		return err
	}

	sshConfigIncludePath := devsyConfig.ContextOption(config.ContextOptionSSHConfigIncludePath)
	if sshConfigIncludePath != "" {
		includePath, err := devssh.ResolveSSHConfigPath(sshConfigIncludePath)
		if err != nil {
			return err
		}
		sshConfigIncludePath = includePath
	}

	owner, err := sshOwner(client)
	if err != nil {
		return err
	}

	return devssh.ConfigureSSHConfig(devssh.SSHConfigParams{
		SSHConfigPath:        path,
		SSHConfigIncludePath: sshConfigIncludePath,
		Context:              client.Context(),
		Workspace:            client.Workspace(),
		User:                 wctx.user,
		Workdir:              wctx.workdir,
		TunnelPort:           wctx.tunnelPort,
		AgentForwarding:      devsyConfig.ContextOptionBool(config.ContextOptionSSHAgentForwarding),
		Provider:             client.Provider(),
		ResolvePreferredHost: func() string { return sshPresentation(client) },
		Owner:                owner,
	})
}

func sshOwner(client client2.BaseWorkspaceClient) (devssh.Owner, error) {
	uid := ""
	if ws := client.WorkspaceConfig(); ws != nil {
		uid = ws.UID
	}

	return devssh.NewOwner(client.Context(), uid)
}

type configureSSHParams struct {
	sshConfigPath        string
	sshConfigIncludePath string
	user                 string
	workdir              string
	gpgagent             bool
	agentForwarding      bool
	devsyHome            string
}

func configureSSH(client client2.BaseWorkspaceClient, params configureSSHParams) error {
	if err := checkPreferredSSHHost(client); err != nil {
		return err
	}

	path, err := devssh.ResolveSSHConfigPath(params.sshConfigPath)
	if err != nil {
		return fmt.Errorf("invalid ssh config path: %w", err)
	}
	sshConfigPath := path

	sshConfigIncludePath := params.sshConfigIncludePath
	if sshConfigIncludePath != "" {
		includePath, err := devssh.ResolveSSHConfigPath(sshConfigIncludePath)
		if err != nil {
			return fmt.Errorf("invalid ssh config include path: %w", err)
		}
		sshConfigIncludePath = includePath
	}

	owner, err := sshOwner(client)
	if err != nil {
		return err
	}

	err = devssh.ConfigureSSHConfig(devssh.SSHConfigParams{
		SSHConfigPath:        sshConfigPath,
		SSHConfigIncludePath: sshConfigIncludePath,
		Context:              client.Context(),
		Workspace:            client.Workspace(),
		User:                 params.user,
		Workdir:              params.workdir,
		GPGAgent:             params.gpgagent,
		AgentForwarding:      params.agentForwarding,
		DevsyHome:            params.devsyHome,
		Provider:             client.Provider(),
		ResolvePreferredHost: func() string { return sshPresentation(client) },
		Owner:                owner,
	})
	if err != nil {
		return err
	}

	return nil
}

func checkPreferredSSHHost(client client2.BaseWorkspaceClient) error {
	ws := client.WorkspaceConfig()
	if ws == nil {
		return nil
	}

	return workspace2.ValidatePreferredSSHHost(client.Context(), ws.ID, sshPresentation(client))
}

func sshPresentation(client client2.BaseWorkspaceClient) string {
	ws := client.WorkspaceConfig()
	if ws == nil {
		return ""
	}

	return ws.PreferredSSHHostCommitted()
}
