package inject

import (
	"bytes"
	"context"
	"io"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const transferSize = 2 << 20

func transferOptions(exec ExecFunc) InjectOptions {
	return InjectOptions{
		Exec: exec,
		LocalFile: func(bool) (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(bytes.Repeat([]byte{42}, transferSize))), nil
		},
		ScriptParams: &Params{
			Command: testCommand, AgentRemotePath: testAgentRemotePath,
			DownloadURLs: &DownloadURLs{}, ExistsCheck: testExistsCheck,
		},
		Timeout: 500 * time.Millisecond,
	}
}

func TestSlowTransferCanOutlastHandshake(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	opts := transferOptions(
		func(_ context.Context, _ string, in io.Reader, out, _ io.Writer) error {
			if err := fakeInjectShHandshake(in, out); err != nil {
				return err
			}
			line, err := readDelimitedLine(in)
			if err != nil {
				return err
			}
			size, err := strconv.Atoi(line)
			if err != nil {
				return err
			}
			for range 8 {
				if _, err := io.CopyN(io.Discard, in, int64(size/8)); err != nil {
					return err
				}
				time.Sleep(100 * time.Millisecond)
			}
			_, err = io.WriteString(out, "done\nstarted\n")
			return err
		},
	)
	opts.Stdout = &out
	executed, err := Inject(t.Context(), opts)
	require.NoError(t, err)
	require.True(t, executed)
	require.Equal(t, "started\n", out.String())
}

const canceledPhase = "canceled"

func stalledInstaller(phase string, cancel context.CancelFunc, finished chan struct{}) ExecFunc {
	return func(ctx context.Context, _ string, in io.Reader, out, _ io.Writer) error {
		defer close(finished)
		if err := fakeInjectShHandshake(in, out); err != nil {
			return err
		}
		if _, err := readDelimitedLine(in); err != nil {
			return err
		}
		if phase == "acknowledgement" {
			if _, err := io.CopyN(io.Discard, in, transferSize); err != nil {
				return err
			}
		}
		if phase == canceledPhase {
			cancel()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
			return io.ErrClosedPipe
		}
	}
}

func TestStalledTransferAndAcknowledgement(t *testing.T) {
	for _, phase := range []string{"payload", "acknowledgement", canceledPhase} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			finished := make(chan struct{})
			opts := transferOptions(stalledInstaller(phase, cancel, finished))
			executed, err := Inject(ctx, opts)
			require.False(t, executed)
			if phase == canceledPhase {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.ErrorIs(t, err, context.DeadlineExceeded)
			}
			select {
			case <-finished:
			case <-time.After(time.Second):
				t.Fatal("installer remained active after failed transfer")
			}
		})
	}
}
