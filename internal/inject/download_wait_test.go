package inject

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	signalDownloading = statusDownloading + "\n"
	signalDone        = statusDone + "\n"
	signalBinary      = "ARM-false\n"
)

func slowDownloadExec(signals ...string) ExecFunc {
	return func(_ context.Context, _ string, in io.Reader, out, _ io.Writer) error {
		if _, err := io.WriteString(out, "ping\n"); err != nil {
			return err
		}
		if _, err := readDelimitedLine(in); err != nil {
			return err
		}
		for _, signal := range signals {
			if err := sendSignal(in, out, signal); err != nil {
				return err
			}
		}
		return nil
	}
}

func sendSignal(in io.Reader, out io.Writer, signal string) error {
	if signal == signalDone {
		time.Sleep(800 * time.Millisecond)
	}
	if _, err := io.WriteString(out, signal); err != nil {
		return err
	}
	if signal != signalBinary {
		return nil
	}
	if _, err := readDelimitedLine(in); err != nil {
		return err
	}
	_, err := io.CopyN(io.Discard, in, transferSize)
	return err
}

func TestSlowDownloadCanOutlastHandshake(t *testing.T) {
	t.Parallel()
	for name, signals := range map[string][]string{
		"download":              {signalDownloading, signalDone},
		"download after inject": {signalBinary, signalDownloading, signalDone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			executed, err := Inject(t.Context(), transferOptions(slowDownloadExec(signals...)))
			require.NoError(t, err)
			require.True(t, executed)
		})
	}
}
