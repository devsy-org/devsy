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
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

const (
	poolCLI             = "pool"
	waitRequestSelector = "--request-id=build-42"
	waitStatusByRequest = `{"v":1,"op":"status","request_id":"build-42"}`
	waitStatusRequest   = `{"v":1,"op":"status","session":"` + sessionsTestID + `"}`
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

func TestPoolWaitPinsRequestID(t *testing.T) {
	const outcome = `,"end_reason":"completed","exit_code":7`
	replies := []string{
		waitReply("queued", ""),
		waitReply("busy", ""),
		waitReply("deleted", outcome),
	}
	requests := serveWaitStatus(t, func(i int, request string) string {
		if i > 0 && strings.Contains(request, `"request_id"`) {
			return strings.ReplaceAll(
				waitReply("deleted", `,"end_reason":"completed","exit_code":0`),
				sessionsTestID,
				"p-jobs-klmnopqrst",
			)
		}
		return replies[min(i, len(replies)-1)]
	})
	stdout, err := executeSessionCLI(t, waitCommandName, sessionsTestPool, waitRequestSelector,
		"--result-format", output.ModeJSON)
	require.NoError(t, err)
	require.JSONEq(t, `{"v":1,"id":"`+sessionsTestID+`","pool":"jobs","state":"deleted",`+
		sessionsTestTimes+outcome+`}`, stdout)
	require.Len(t, requests, 3)
	require.JSONEq(t, waitStatusByRequest, <-requests)
	for range 2 {
		require.JSONEq(t, waitStatusRequest, <-requests)
	}
}

func TestPoolWaitReturnsFirstEndedRequest(t *testing.T) {
	for _, format := range []string{output.ModeJSON, output.ModeText} {
		t.Run(format, func(t *testing.T) {
			requests := serveWaitReplies(
				t,
				waitReply("deleted", `,"end_reason":"completed","exit_code":7`),
			)
			byKey, err := executeSessionCLI(
				t,
				waitCommandName,
				sessionsTestPool,
				waitRequestSelector,
				"--result-format",
				format,
			)
			require.NoError(t, err)
			bySession, err := executeSessionCLI(
				t,
				waitCommandName,
				sessionsTestPool,
				sessionsTestID,
				"--result-format",
				format,
			)
			require.NoError(t, err)
			require.NotEmpty(t, bySession)
			require.Equal(t, bySession, byKey)
			require.Len(t, requests, 2)
			require.JSONEq(t, waitStatusByRequest, <-requests)
			require.JSONEq(t, waitStatusRequest, <-requests)
		})
	}
}

func TestPoolWaitReturnsEndedSessionsWithoutReason(t *testing.T) {
	for _, state := range []string{"failed", "reclaiming", "orphaned", "deleted"} {
		t.Run(state, func(t *testing.T) {
			requests := serveWaitReplies(t, waitReply(state, ""))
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
			require.Len(t, requests, 1)
			require.JSONEq(t, waitStatusRequest, <-requests)
		})
	}
}

func TestPoolWaitTimeout(t *testing.T) {
	for _, tc := range []struct{ name, reply, selector, request string }{
		{"running session", waitReply("busy", ""), sessionsTestID, waitStatusRequest},
		{"unanswered session lookup", "", sessionsTestID, waitStatusRequest},
		{"resolved request", waitReply("busy", ""), waitRequestSelector, waitStatusByRequest},
		{"unanswered request lookup", "", waitRequestSelector, waitStatusByRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := serveWaitReplies(t, tc.reply)
			stdout, err := executeSessionCLI(
				t,
				waitCommandName,
				sessionsTestPool,
				tc.selector,
				"--timeout",
				"200ms",
			)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.Empty(t, stdout)
			require.Len(t, requests, 1)
			require.JSONEq(t, tc.request, <-requests)
		})
	}
}

func TestPoolWaitStopsWhenCanceled(t *testing.T) {
	requests := serveWaitReplies(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	root := &cobra.Command{Use: "devsy", SilenceErrors: true}
	root.AddCommand(NewPoolCmd(flags.DefineGlobalFlags(root.PersistentFlags())))
	var stdout bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(io.Discard)
	root.SetArgs([]string{poolCLI, waitCommandName, sessionsTestPool, waitRequestSelector})
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	select {
	case request := <-requests:
		require.JSONEq(t, waitStatusByRequest, request)
	case err := <-done:
		t.Fatalf("wait exited before looking up the request: %v", err)
	case <-ctx.Done():
		t.Fatal("wait never looked up the request")
	}
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	require.Empty(t, stdout.String())
	require.Empty(t, requests)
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
	for range 2 {
		require.JSONEq(t, waitStatusRequest, <-requests)
	}
}

func TestPoolWaitUnknownRequestMatchesStatusError(t *testing.T) {
	requests := serveWaitReplies(
		t,
		`{"type":"error","code":"invalid_request","message":"session is unavailable"}`,
	)
	for _, command := range []string{sessionStatusOp, waitCommandName} {
		stdout, err := executeSessionCLI(t, command, sessionsTestPool, waitRequestSelector)
		var cliError *clierr.CLIError
		require.ErrorAs(t, err, &cliError)
		require.Equal(t, clierr.Code("invalid_request"), cliError.Code)
		require.ErrorContains(t, err, "session is unavailable")
		require.Empty(t, stdout)
	}
	require.Len(t, requests, 2)
	for range 2 {
		require.JSONEq(t, waitStatusByRequest, <-requests)
	}
}

func TestPoolWaitRejectsNegativeTimeout(t *testing.T) {
	requests := serveWaitReplies(t, waitReply("deleted", ""))
	for _, selector := range []string{sessionsTestID, waitRequestSelector} {
		stdout, err := executeSessionCLI(
			t,
			waitCommandName,
			sessionsTestPool,
			selector,
			"--timeout=-1s",
		)
		require.ErrorContains(t, err, "--timeout cannot be negative")
		require.Empty(t, stdout)
	}
	require.Empty(t, requests)
}

func serveWaitReplies(t *testing.T, replies ...string) <-chan string {
	t.Helper()
	return serveWaitStatus(t, func(i int, _ string) string {
		return replies[min(i, len(replies)-1)]
	})
}

func serveWaitStatus(t *testing.T, reply func(int, string) string) <-chan string {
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
			answerWaitRequest(
				conn,
				func(request string) string { return reply(i, request) },
				requests,
			)
		}
	}()
	return requests
}

func answerWaitRequest(conn net.Conn, replyFor func(string) string, requests chan<- string) {
	defer func() { _ = conn.Close() }()
	if conn.SetDeadline(time.Now().Add(3*time.Second)) != nil {
		return
	}
	var request json.RawMessage
	if json.NewDecoder(conn).Decode(&request) != nil {
		return
	}
	raw := string(request)
	requests <- raw
	reply := replyFor(raw)
	if reply == "" {
		_, _ = io.Copy(io.Discard, conn)
		return
	}
	_, _ = io.WriteString(conn, reply+"\n")
}
