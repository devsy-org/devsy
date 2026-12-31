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

func TestSSHCommandEnvironment(t *testing.T) {
	t.Setenv("DEVSY_TEST_QUERY", "default")
	t.Setenv("DEVSY_TEST_COPIED", "a=b")
	cmd := SSHCmd{
		SendEnvVars: []string{"DEVSY_TEST_QUERY", "DEVSY_TEST_COPIED"},
		SetEnvVars: []string{
			"DEVSY_TEST_QUERY=page=1&limit=2",
			"EMPTY=",
			"REPEAT=first",
			"REPEAT==",
		},
	}
	require.NoError(t, cmd.prepareSession())
	assert.Equal(t, map[string]string{
		"DEVSY_TEST_QUERY":  "page=1&limit=2",
		"DEVSY_TEST_COPIED": "a=b",
		"EMPTY":             "",
		"REPEAT":            "=",
	}, cmd.environment)
}

func TestSSHCommandRejectsMalformedAssignments(t *testing.T) {
	for _, input := range []string{"missing-separator", "=missing-name"} {
		cmd := SSHCmd{SetEnvVars: []string{input}}
		err := cmd.prepareSession()
		require.ErrorContains(t, err, "NAME=VALUE")
		assert.NotContains(t, err.Error(), input)
	}
}

func TestSSHCommandAllowsManagedReverseMapping(t *testing.T) {
	cmd := SSHCmd{Command: "pwd", ReverseForwardPorts: []string{"9000:localhost:9001"}}
	require.ErrorContains(t, cmd.prepareSession(), "separate SSH sessions")
	cmd.GPGAgentForwarding = true
	require.NoError(t, cmd.prepareSession())
	cmd.ForwardPorts = []string{"8000:localhost:8001"}
	require.ErrorContains(t, cmd.prepareSession(), "separate SSH sessions")
}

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
