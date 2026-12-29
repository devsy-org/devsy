//go:build linux || darwin

package pool

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

const (
	poolCLI           = "pool"
	waitStatusRequest = `{"v":1,"op":"status","session":"` + sessionsTestID + `"}`
)

func waitReply(state, outcome string) string {
	return `{"type":"status","record":{"v":1,"id":"` + sessionsTestID + `","pool":"jobs","state":"` +
		state + `",` + sessionsTestTimes + outcome + `}}`
}

func TestPoolWaitPrintsOneRecordForFailedJob(t *testing.T) {
	const outcome = `,"end_reason":"failed","exit_code":7`
	requests := serveWaitReplies(t, waitReply("busy", ""), waitReply("busy", outcome))
	stdout, err := executeSessionCLI(
		t,
		waitCommandName,
		sessionsTestPool,
		sessionsTestID,
		"--result-format",
		output.ModeJSON,
	)
	require.NoError(t, err)
	require.JSONEq(t, `{"v":1,"id":"`+sessionsTestID+`","pool":"jobs","state":"busy",`+
		sessionsTestTimes+outcome+`}`, stdout)
	require.Len(t, requests, 2)
	for range 2 {
		require.JSONEq(t, waitStatusRequest, <-requests)
	}
}

func TestPoolWaitReturnsEndedSessionsWithoutReason(t *testing.T) {
	for _, state := range []string{"failed", "reclaiming", "orphaned", "deleted"} {
		t.Run(state, func(t *testing.T) {
			serveWaitReplies(t, waitReply(state, ""))
			stdout, err := executeSessionCLI(
				t,
				waitCommandName,
				sessionsTestPool,
				sessionsTestID,
				"--result-format",
				output.ModeText,
			)
			require.NoError(t, err)
			require.Contains(t, stdout, "State: "+state)
			require.NotContains(t, stdout, "End reason")
		})
	}
}

func TestPoolWaitTimeout(t *testing.T) {
	for _, tc := range []struct{ name, reply string }{
		{"running job", waitReply("busy", "")},
		{"unanswered status", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := serveWaitReplies(t, tc.reply)
			stdout, err := executeSessionCLI(
				t,
				waitCommandName,
				sessionsTestPool,
				sessionsTestID,
				"--timeout",
				"200ms",
			)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.Empty(t, stdout)
			require.JSONEq(t, waitStatusRequest, <-requests)
		})
	}
}

func TestPoolWaitStopsWhenCanceled(t *testing.T) {
	requests := serveWaitReplies(t, waitReply("busy", ""))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	root := &cobra.Command{Use: "devsy", SilenceErrors: true}
	root.AddCommand(NewPoolCmd(flags.DefineGlobalFlags(root.PersistentFlags())))
	var stdout bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(io.Discard)
	root.SetArgs([]string{poolCLI, waitCommandName, sessionsTestPool, sessionsTestID})
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	require.JSONEq(t, waitStatusRequest, <-requests)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	require.Empty(t, stdout.String())
}

func TestPoolWaitFailsOnStatusError(t *testing.T) {
	requests := serveWaitReplies(
		t,
		waitReply("busy", ""),
		`{"type":"error","code":"invalid_request","message":"session is unavailable"}`,
	)
	stdout, err := executeSessionCLI(t, waitCommandName, sessionsTestPool, sessionsTestID)
	var cliError *clierr.CLIError
	require.ErrorAs(t, err, &cliError)
	require.Equal(t, clierr.Code("invalid_request"), cliError.Code)
	require.Empty(t, stdout)
	require.Len(t, requests, 2)
}

func TestPoolWaitRejectsNegativeTimeout(t *testing.T) {
	_, err := executeSessionCLI(
		t,
		waitCommandName,
		sessionsTestPool,
		sessionsTestID,
		"--timeout=-1s",
	)
	require.ErrorContains(t, err, "--timeout cannot be negative")
}

func serveWaitReplies(t *testing.T, replies ...string) <-chan string {
	t.Helper()
	home := shortPoolTemp(t)
	t.Setenv("DEVSY_HOME", home)
	socketDir := filepath.Join(home, "pools", sessionsTestPool)
	require.NoError(t, os.MkdirAll(socketDir, 0o700))
	listener, err := (&net.ListenConfig{}).Listen(
		t.Context(),
		"unix",
		filepath.Join(socketDir, "pool.sock"),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	requests := make(chan string, 16)
	go func() {
		for i := 0; ; i++ {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			answerWaitRequest(conn, replies[min(i, len(replies)-1)], requests)
		}
	}()
	return requests
}

func answerWaitRequest(conn net.Conn, reply string, requests chan<- string) {
	defer func() { _ = conn.Close() }()
	if conn.SetDeadline(time.Now().Add(3*time.Second)) != nil {
		return
	}
	var request json.RawMessage
	if json.NewDecoder(conn).Decode(&request) != nil {
		return
	}
	requests <- string(request)
	if reply == "" {
		_, _ = io.Copy(io.Discard, conn)
		return
	}
	_, _ = io.WriteString(conn, reply+"\n")
}
