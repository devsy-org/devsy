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
	"github.com/devsy-org/devsy/internal/toolcontract"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

const (
	sessionsTestPool  = "jobs"
	sessionsTestID    = "p-jobs-abcdefghij"
	sessionsTestTimes = `"created":"2026-01-01T00:00:00Z","updated":"2026-01-01T00:00:01Z"`
	sessionCancelCLI  = "cancel"
)

func TestPoolSessionsList(t *testing.T) {
	const record = `{"v":1,"id":"` + sessionsTestID + `","pool":"jobs","state":"busy",` + sessionsTestTimes + `}`
	for _, tc := range []struct {
		name, format, reply, want string
	}{
		{
			"empty JSON", output.ModeJSON, `{"type":"list","sessions":[]}`,
			`{"sessions":[],"truncated":false}`,
		},
		{
			"truncated JSON", output.ModeJSON, `{"type":"list","sessions":[` + record + `],"truncated":true}`,
			`{"sessions":[` + record + `],"truncated":true}`,
		},
		{
			"truncated text", output.ModeText, `{"type":"list","sessions":[` + record + `],"truncated":true}`,
			"List truncated by the pool.",
		},
		{"empty text", output.ModeText, `{"type":"list","sessions":[]}`, "No sessions."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := serveSessionReply(t, tc.reply)
			stdout, err := executeSessionCLI(
				t,
				listSessionsOp,
				sessionsTestPool,
				"--result-format",
				tc.format,
			)
			require.NoError(t, err)
			if tc.format == output.ModeJSON {
				require.JSONEq(t, tc.want, stdout)
			} else {
				require.Contains(t, stdout, tc.want)
			}
			require.JSONEq(t, `{"v":1,"op":"list"}`, <-got)
		})
	}
}

func TestPoolSessionContract(t *testing.T) {
	contract, err := toolcontract.Load()
	require.NoError(t, err)
	const record = `{"v":1,"id":"` + sessionsTestID + `","pool":"jobs","state":"deleted",` +
		sessionsTestTimes + `,"reason":"pool_restart","end_reason":"completed",` +
		`"ended_at":"2026-01-01T00:00:01Z","exit_code":0}`
	serveSessionReply(t, `{"type":"list","sessions":[`+record+`],"truncated":true}`)
	stdout, err := executeSessionCLI(
		t,
		listSessionsOp,
		sessionsTestPool,
		"--result-format",
		output.ModeJSON,
	)
	require.NoError(t, err)
	var list map[string]any
	require.NoError(t, json.Unmarshal([]byte(stdout), &list))
	require.NoError(t, contract.CheckOutput("poolSessionList", list))
	require.Equal(t, true, list["truncated"])
	rows, ok := list["sessions"].([]any)
	require.True(t, ok)
	require.Len(t, rows, 1)
	row, ok := rows[0].(map[string]any)
	require.True(t, ok)
	require.NoError(t, contract.CheckOutput("poolSession", row))
	for field := range contract.Outputs["poolSession"] {
		require.Contains(t, row, field)
	}
	require.Zero(t, row["exit_code"])
}

func TestPoolSessionsStatus(t *testing.T) {
	const record = `{"v":1,"id":"` + sessionsTestID + `","pool":"jobs","state":"deleted",` +
		sessionsTestTimes + `,"end_reason":"completed","exit_code":0}`
	for _, format := range []string{output.ModeJSON, output.ModeText} {
		t.Run(format, func(t *testing.T) {
			got := serveSessionReply(t, `{"type":"status","record":`+record+`}`)
			stdout, err := executeSessionCLI(
				t,
				sessionStatusOp,
				sessionsTestPool,
				sessionsTestID,
				"--result-format",
				format,
			)
			require.NoError(t, err)
			if format == output.ModeJSON {
				require.JSONEq(t, record, stdout)
			} else {
				require.Contains(t, stdout, sessionsTestID)
				require.Contains(t, stdout, "deleted")
				require.Contains(t, stdout, "completed")
				require.Contains(t, stdout, "Exit code: 0")
			}
			require.JSONEq(t, `{"v":1,"op":"status","session":"`+sessionsTestID+`"}`, <-got)
		})
	}
}

func TestPoolListShowsOutcomeSeparatelyFromCleanup(t *testing.T) {
	serveSessionReply(t, `{"type":"list","sessions":[
		{"id":"running","state":"busy",`+sessionsTestTimes+`},
		{"id":"passed","state":"deleted",`+sessionsTestTimes+`,"end_reason":"completed","exit_code":0},
		{"id":"timed","state":"deleted",`+sessionsTestTimes+`,"end_reason":"job_timeout","exit_code":124},
		{"id":"expired","state":"reclaiming",`+sessionsTestTimes+`,"end_reason":"ttl"}
	]}`)
	out, err := executeSessionCLI(
		t,
		listSessionsOp,
		sessionsTestPool,
		"--result-format",
		output.ModeText,
	)
	require.NoError(t, err)
	require.Regexp(t, `running +busy +\S+ +- +-\n`, out)
	require.Regexp(t, `passed +deleted +\S+ +completed +0\n`, out)
	require.Regexp(t, `timed +deleted +\S+ +job_timeout +124\n`, out)
	require.Regexp(t, `expired +reclaiming +\S+ +ttl +-\n`, out)
}

func TestPoolStatusSelectors(t *testing.T) {
	requests := serveWaitReplies(t, waitReply("deleted", ""))
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{sessionsTestPool}, "arg(s)"},
		{[]string{sessionsTestPool, "--request-id="}, "must not be empty"},
		{[]string{sessionsTestPool, sessionsTestID, "--request-id=job"}, "not both"},
		{[]string{"--request-id=job"}, "arg(s)"},
	} {
		for _, command := range []string{sessionStatusOp, waitCommandName} {
			out, err := executeSessionCLI(t, append([]string{command}, tc.args...)...)
			require.Empty(t, out)
			require.ErrorContains(t, err, tc.want)
		}
	}
	require.Empty(t, requests)
}

func TestPoolSessionsCancel(t *testing.T) {
	const exit = `{"type":"exit","session":"` + sessionsTestID + `",`
	for _, tc := range []struct {
		name, format, reply, want string
	}{
		{
			"interrupted", output.ModeJSON, exit + `"code":130,"end_reason":"interrupted"}`,
			`{"session":"` + sessionsTestID + `","exit_code":130,"end_reason":"interrupted"}`,
		},
		{
			"already ended", output.ModeText, exit + `"code":0,"end_reason":"completed"}`,
			sessionsTestID + ": completed (exit code 0)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := serveSessionReply(t, tc.reply)
			stdout, err := executeSessionCLI(
				t,
				sessionCancelCLI,
				sessionsTestPool,
				sessionsTestID,
				"--result-format",
				tc.format,
			)
			require.NoError(t, err)
			if tc.format == output.ModeJSON {
				require.JSONEq(t, tc.want, stdout)
			} else {
				require.Contains(t, stdout, tc.want)
			}
			require.JSONEq(t, `{"v":1,"op":"end","session":"`+sessionsTestID+`"}`, <-got)
		})
	}
}

func TestPoolSessionsErrors(t *testing.T) {
	for _, op := range []string{sessionStatusOp, sessionCancelCLI} {
		t.Run(op, func(t *testing.T) {
			serveSessionReply(
				t,
				`{"type":"error","code":"invalid_request","message":"session is unavailable"}`,
			)
			stdout, err := executeSessionCLI(
				t,
				op,
				sessionsTestPool,
				sessionsTestID,
				"--result-format",
				output.ModeJSON,
			)
			require.Empty(t, stdout)
			var cliError *clierr.CLIError
			require.ErrorAs(t, err, &cliError)
			require.Equal(t, clierr.Code("invalid_request"), cliError.Code)
			require.ErrorContains(t, err, "session is unavailable")
		})
	}
}

func TestPoolSessionsRejectsMissingResult(t *testing.T) {
	for _, tc := range []struct{ name, reply string }{
		{sessionStatusOp, `{"type":"status"}`},
		{sessionCancelCLI, `{"type":"exit","session":"` + sessionsTestID + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			serveSessionReply(t, tc.reply)
			stdout, err := executeSessionCLI(t, tc.name, sessionsTestPool, sessionsTestID)
			require.Empty(t, stdout)
			require.ErrorContains(t, err, "invalid pool "+tc.name+" response")
		})
	}
}

func TestPoolSessionsUsage(t *testing.T) {
	for _, args := range [][]string{
		{listSessionsOp},
		{listSessionsOp, sessionsTestPool, sessionsTestID},
		{sessionStatusOp, sessionsTestPool},
		{sessionCancelCLI, sessionsTestPool},
	} {
		stdout, err := executeSessionCLI(t, args...)
		require.Empty(t, stdout)
		require.ErrorContains(t, err, "arg(s)")
	}
}

func serveSessionReply(t *testing.T, reply string) <-chan string {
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
	got := make(chan string, 1)
	go func() {
		defer close(got)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		if conn.SetDeadline(time.Now().Add(3*time.Second)) != nil {
			return
		}
		var request json.RawMessage
		if json.NewDecoder(conn).Decode(&request) == nil {
			got <- string(request)
			_, _ = io.WriteString(conn, reply+"\n")
		}
	}()
	return got
}

func executeSessionCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	t.Setenv("DEVSY_UI", "")
	var stdout bytes.Buffer
	root := &cobra.Command{Use: "devsy", SilenceErrors: true}
	root.AddCommand(NewPoolCmd(flags.DefineGlobalFlags(root.PersistentFlags())))
	root.SetOut(&stdout)
	root.SetErr(io.Discard)
	root.SetArgs(append([]string{"pool"}, args...))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err := root.ExecuteContext(ctx)
	return stdout.String(), err
}
