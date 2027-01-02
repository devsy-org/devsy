package workspace

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/devsy-org/devsy/cmd/machine"
	"github.com/devsy-org/devsy/internal/tunnel"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
)

func (cmd *SSHCmd) runInteractiveResumable(
	ctx context.Context,
	server tunnel.ServerCommandOptions,
	params runInteractiveTunnelSessionParams,
) error {
	session := cmd.resume
	session.setStart(func() {
		session.finish(cmd.runInteractiveOverStream(session, params))
	})
	err := session.serve(ctx, devssh.RunOptions{
		Client:  params.containerClient,
		Command: tunnel.BuildSSHServerCommand(session.sessionOptions(server)),
		Stderr:  params.writer,
		EnvVars: params.envVars,
	})
	if !errors.Is(err, errResumeUnsupported) {
		return err
	}
	log.Debugf("workspace agent does not resume sessions, using a plain connection")
	session.markLegacy(attemptFrom(ctx))
	return cmd.runInteractiveTunnelSession(ctx, params)
}

func (cmd *SSHCmd) runInteractiveOverStream(
	session *stdioResume,
	params runInteractiveTunnelSessionParams,
) error {
	return machine.StartSSHSession(session.base(), machine.StartSSHSessionOptions{
		User:     cmd.User,
		Command:  params.remoteCommand,
		Terminal: cmd.Session != "",
		AgentForwarding: cmd.AgentForwarding &&
			params.devsyConfig.ContextOption(
				config.ContextOptionSSHAgentForwarding,
			) == config.BoolTrue,
		SessionOptions: machine.SSHSessionOptions{
			TermMode:        cmd.TermMode,
			InstallTerminfo: cmd.InstallTerminfo,
			EnvVars:         params.envVars,
		},
		Exec: func(_ context.Context, stdin io.Reader, stdout io.Writer, _ io.Writer) error {
			go func() {
				_, _ = io.Copy(session.stream, stdin)
				_ = session.stream.Close()
			}()
			_, _ = io.Copy(stdout, session.stream)
			return nil
		},
		Stderr: os.Stderr,
	})
}
