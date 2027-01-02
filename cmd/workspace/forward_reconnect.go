package workspace

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"golang.org/x/crypto/ssh"
)

const transportCloseWait = time.Second

type forwardAttempt struct {
	lost  atomic.Bool
	ready func()
	bound *sync.Map
}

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
	cmd.forwards.ready()
	lost := &cmd.forwards.lost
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
	run.bound = cmd.forwards.bound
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
		func(ctx context.Context, state *forwardAttempt) error {
			attempt := *cmd
			attempt.forwards = state
			err := attempt.run(ctx, devsyConfig, client)
			cmd.NoStart = true
			return err
		})
}

func reconnectForwards(
	ctx context.Context,
	retry resumeRetry,
	attempt func(context.Context, *forwardAttempt) error,
) error {
	bound := &sync.Map{}
	for {
		state := &forwardAttempt{bound: bound}
		err := runSetupBounded(ctx, retry, state, attempt)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if state.lost.Load() {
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

func runSetupBounded(
	ctx context.Context,
	retry resumeRetry,
	state *forwardAttempt,
	attempt func(context.Context, *forwardAttempt) error,
) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	state.ready = func() {}
	if !retry.lostAt.IsZero() {
		timer := time.AfterFunc(retry.giveUp-time.Since(retry.lostAt), func() {
			cancel(clierr.ErrConnectionLost)
		})
		defer timer.Stop()
		state.ready = func() { timer.Stop() }
	}
	err := attempt(ctx, state)
	if errors.Is(context.Cause(ctx), clierr.ErrConnectionLost) {
		return clierr.ErrConnectionLost
	}
	return err
}

func forwardsEnded(err error, lostAt time.Time) (bool, error) {
	if err == nil || lostAt.IsZero() {
		return true, err
	}
	if errors.Is(err, clierr.ErrWorkspaceNotRunning) || errors.Is(err, clierr.ErrConnectionLost) {
		return true, clierr.ErrConnectionLost
	}
	log.Debugf("reconnect port forwards: %v", err)
	return false, nil
}
