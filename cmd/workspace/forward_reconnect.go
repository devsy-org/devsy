package workspace

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"golang.org/x/crypto/ssh"
)

const transportCloseWait = time.Second

func (cmd *SSHCmd) forwardsPorts() bool {
	return len(cmd.ForwardPorts) > 0 || cmd.standaloneReverse()
}

func (cmd *SSHCmd) watchForwards(
	ctx context.Context,
	sshClient *ssh.Client,
	run portForwardRun,
) error {
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	lost := cmd.forwardsLost
	if cmd.SSHKeepAliveInterval != DisableSSHKeepAlive {
		go startSSHKeepAliveWithOptions(watchCtx, sshClient, sshKeepAliveOptions{
			interval:     cmd.SSHKeepAliveInterval,
			probeTimeout: sshKeepAliveProbeTimeout,
			maxFailures:  sshKeepAliveMaxFailures,
			onLost: func() {
				lost.Store(true)
				_ = sshClient.Close()
			},
		})
	}
	closed := make(chan struct{})
	go func() {
		_ = sshClient.Wait()
		close(closed)
	}()
	err := runPortForwards(ctx, sshClient, run)
	select {
	case <-closed:
		lost.Store(true)
	case <-time.After(transportCloseWait):
	}
	return err
}

func (cmd *SSHCmd) runReconnectingForwards(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	return reconnectForwards(ctx, resumeRetry{giveUp: resumeGiveUp()},
		func(lost *atomic.Bool) error {
			attempt := *cmd
			attempt.forwardsLost = lost
			err := attempt.run(ctx, devsyConfig, client)
			cmd.NoStart = true
			return err
		})
}

func reconnectForwards(
	ctx context.Context,
	retry resumeRetry,
	attempt func(lost *atomic.Bool) error,
) error {
	for {
		var lost atomic.Bool
		err := attempt(&lost)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if lost.Load() {
			log.Warnf("Lost the connection to the workspace. Reconnecting the port forwards.")
			retry.lostAt, retry.delay = time.Now(), resumeRetryFirst
		} else if done, result := forwardsEnded(err, retry.lostAt); done {
			return result
		}
		if err := retry.wait(ctx); err != nil {
			return err
		}
	}
}

func forwardsEnded(err error, lostAt time.Time) (bool, error) {
	if err == nil || lostAt.IsZero() {
		return true, err
	}
	if errors.Is(err, clierr.ErrWorkspaceNotRunning) {
		return true, clierr.ErrConnectionLost
	}
	log.Debugf("reconnect port forwards: %v", err)
	return false, nil
}
