package tunnel

import (
	"context"
	"io"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"
)

const answerAfterEOFEnv = "DEVSY_TEST_ANSWER_AFTER_EOF"

func TestAnswerAfterEOFProcess(_ *testing.T) {
	if os.Getenv(answerAfterEOFEnv) == "" {
		return
	}
	request, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(1)
	}
	_, _ = os.Stdout.Write(append([]byte("answer to "), request...))
	os.Exit(0)
}

func dialAnswerAfterEOF(ctx context.Context) (io.ReadWriteCloser, error) {
	//nolint:gosec // re-runs this test binary
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAnswerAfterEOFProcess$")
	cmd.Env = append(os.Environ(), answerAfterEOFEnv+"=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &processConn{cmd: cmd, stdin: stdin, stdout: stdout}, nil
}

func TestLocalTunnel_HalfCloseKeepsProcessResponse(t *testing.T) {
	tun, err := NewLocalTunnel(t.Context(), LocalTunnelOptions{
		BasePort: 19300,
		DialFunc: dialAnswerAfterEOF,
	})
	require.NoError(t, err)
	defer func() { _ = tun.Close() }()

	response := sendAndReceive(t, tun.Addr(), []byte("request"))

	require.Equal(t, "answer to request", string(response))
}
