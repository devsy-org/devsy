package workspace

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/exitcode"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"golang.org/x/term"
)

const (
	stdioKeepAliveInterval    = 15 * time.Second
	stdioKeepAliveMaxFailures = 4
)

var connectionLostExitGrace = 5 * time.Second

func (cmd *SSHCmd) Run(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	if err := cmd.prepareSession(); err != nil {
		return err
	}
	runCtx, drop := context.WithCancelCause(ctx)
	defer drop(nil)
	cmd.dropConnection = drop
	cmd.restoreTerminal = saveTerminal(os.Stdin)

	if resumeEnabled() && cmd.forwardsPorts() {
		return connectionResult(runCtx, cmd.runReconnectingForwards(runCtx, devsyConfig, client))
	}
	if resumeEnabled() && !cmd.forwardingOnly {
		return connectionResult(runCtx, cmd.runResumable(runCtx, devsyConfig, client))
	}
	return connectionResult(runCtx, cmd.run(runCtx, devsyConfig, client))
}

func connectionResult(ctx context.Context, err error) error {
	if errors.Is(context.Cause(ctx), clierr.ErrConnectionLost) {
		return clierr.ErrConnectionLost
	}
	if ctx.Err() != nil && errors.Is(err, clierr.ErrConnectionLost) {
		return ctx.Err()
	}
	return err
}

func saveTerminal(file *os.File) func() {
	fd := int(file.Fd()) // #nosec G115 -- fd is always a valid file descriptor
	state, err := term.GetState(fd)
	if err != nil {
		return func() {}
	}
	return func() { _ = term.Restore(fd, state) }
}

func (cmd *SSHCmd) stdioKeepAlive() sshKeepAliveOptions {
	interval := cmd.SSHKeepAliveInterval
	if !cmd.keepAliveIntervalSet {
		interval = min(interval, stdioKeepAliveInterval)
	}
	return sshKeepAliveOptions{
		interval:     interval,
		probeTimeout: sshKeepAliveProbeTimeout,
		maxFailures:  stdioKeepAliveMaxFailures,
		onLost:       cmd.connectionLost,
	}
}

func (cmd *SSHCmd) watchStdioConnection(ctx context.Context, client sshKeepAliveClient) {
	opts := cmd.stdioKeepAlive()
	if opts.interval <= DisableSSHKeepAlive {
		return
	}
	go startSSHKeepAliveWithOptions(ctx, client, opts)
}

func (cmd *SSHCmd) connectionLost() {
	log.Errorf("Lost the connection to the workspace: it stopped answering. " +
		"Connect again to continue.")
	if cmd.dropConnection != nil {
		cmd.dropConnection(clierr.ErrConnectionLost)
	}
	exit := cmd.exit
	if exit == nil {
		exit = os.Exit
	}
	restore := cmd.restoreTerminal
	time.AfterFunc(connectionLostExitGrace, func() {
		if restore != nil {
			restore()
		}
		exit(exitcode.ConnectionLost)
	})
}
