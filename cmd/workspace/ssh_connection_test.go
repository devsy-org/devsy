package workspace

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/exitcode"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type silentClient struct{ closed chan struct{} }

func (c *silentClient) SendRequest(
	string, bool, []byte,
) (ok bool, reply []byte, err error) {
	<-c.closed
	return false, nil, errors.New("closed")
}

func (c *silentClient) Close() error {
	close(c.closed)
	return nil
}

func TestSilentStdioConnectionDropsRunAndExits(t *testing.T) {
	grace := connectionLostExitGrace
	connectionLostExitGrace = 10 * time.Millisecond
	t.Cleanup(func() { connectionLostExitGrace = grace })

	ctx, drop := context.WithCancelCause(t.Context())
	defer drop(nil)
	exited := make(chan int, 1)
	cmd := &SSHCmd{dropConnection: drop, exit: func(code int) { exited <- code }}
	client := &silentClient{closed: make(chan struct{})}

	startSSHKeepAliveWithOptions(ctx, client, sshKeepAliveOptions{
		interval:     time.Millisecond,
		probeTimeout: time.Millisecond,
		maxFailures:  2,
		onLost:       cmd.connectionLost,
	})

	select {
	case code := <-exited:
		assert.Equal(t, exitcode.ConnectionLost, code)
	case <-time.After(5 * time.Second):
		t.Fatal("process was not told to exit")
	}
	require.ErrorIs(t, context.Cause(ctx), clierr.ErrConnectionLost)
	require.ErrorIs(t, connectionResult(ctx, nil), clierr.ErrConnectionLost)
}

func TestConnectionResultKeepsUserCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := connectionResult(ctx, clierr.ErrConnectionLost)

	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, clierr.ErrConnectionLost)
}

func TestStdioKeepAliveEndsDeadConnectionInAboutAMinute(t *testing.T) {
	cmd := &SSHCmd{SSHKeepAliveInterval: 55 * time.Second}

	opts := cmd.stdioKeepAlive()

	detection := time.Duration(opts.maxFailures)*opts.interval + opts.probeTimeout
	assert.LessOrEqual(t, detection, 75*time.Second)
	assert.GreaterOrEqual(t, detection-opts.interval, 45*time.Second)
}

func TestStdioKeepAliveHonoursTheFlag(t *testing.T) {
	explicit := &SSHCmd{SSHKeepAliveInterval: 2 * time.Minute, keepAliveIntervalSet: true}
	assert.Equal(t, 2*time.Minute, explicit.stdioKeepAlive().interval)

	disabled := &SSHCmd{SSHKeepAliveInterval: DisableSSHKeepAlive, keepAliveIntervalSet: true}
	assert.Equal(t, DisableSSHKeepAlive, disabled.stdioKeepAlive().interval)
}
