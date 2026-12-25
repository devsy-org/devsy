package transport

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCallbackConnCloseGraceLetsCallbackExitOnEOF(t *testing.T) {
	result := make(chan error, 1)
	conn, err := OpenCallbackConn(
		t.Context(),
		func(ctx context.Context, stdin io.Reader, _ io.Writer) error {
			_, readErr := io.ReadAll(stdin)
			select {
			case <-ctx.Done():
				result <- ctx.Err()
			default:
				result <- readErr
			}
			return nil
		},
		CallbackConnOptions{CloseGrace: time.Minute},
	)
	require.NoError(t, err)

	require.NoError(t, conn.Close())
	require.NoError(t, conn.Wait())
	require.NoError(t, <-result, "stdin must end in EOF before any cancellation")
}

func TestCallbackConnCloseGraceCancelsStuckCallback(t *testing.T) {
	conn, err := OpenCallbackConn(
		t.Context(),
		func(ctx context.Context, _ io.Reader, _ io.Writer) error {
			<-ctx.Done()
			return ctx.Err()
		},
		CallbackConnOptions{CloseGrace: 10 * time.Millisecond},
	)
	require.NoError(t, err)

	require.NoError(t, conn.Close())
	require.ErrorIs(t, conn.Wait(), context.Canceled)
}
