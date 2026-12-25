package agent

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInjectAgentChecksVersionOnlyAfterInstalling(t *testing.T) {
	cases := []struct {
		name        string
		signal      string
		skipVersion bool
		wantExecs   int
	}{
		{name: "agent already current", signal: "current", wantExecs: 1},
		{name: "agent just installed", signal: "done", wantExecs: 2},
		{name: "version check disabled", signal: "done", skipVersion: true, wantExecs: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			execs := 0
			exec := func(_ context.Context, _ string, stdin io.Reader, stdout, _ io.Writer) error {
				execs++
				if execs > 1 {
					_, err := io.WriteString(stdout, "v1.2.3\n")
					return err
				}
				if _, err := io.WriteString(stdout, "ping\n"); err != nil {
					return err
				}
				pong := make([]byte, len("pong\n"))
				if _, err := io.ReadFull(stdin, pong); err != nil {
					return err
				}
				_, err := io.WriteString(stdout, tc.signal+"\n")
				return err
			}

			err := InjectAgent(t.Context(), &InjectOptions{
				Exec:                        exec,
				Stdin:                       strings.NewReader(""),
				LocalVersion:                "v1.2.3",
				SkipVersionCheck:            tc.skipVersion,
				PreferDownloadFromRemoteUrl: new(false),
			})

			require.NoError(t, err)
			assert.Equal(t, tc.wantExecs, execs)
		})
	}
}
