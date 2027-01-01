package pool

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/spf13/cobra"
)

const (
	listSessionsOp    = "list"
	sessionStatusOp   = "status"
	requestIDFlag     = "request-id"
	cancelSessionOp   = "end"
	sessionQueryWait  = 10 * time.Second
	sessionCancelWait = time.Minute
	maxSessionReply   = 1 << 20
)

type sessionCommand struct {
	use, short, op string
	args           cobra.PositionalArgs
}

type sessionRequest struct {
	Version   int    `json:"v"`
	Op        string `json:"op"`
	Session   string `json:"session,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

type sessionReply struct {
	sessionList
	Type      string           `json:"type"`
	Record    *session.Session `json:"record"`
	Code      json.RawMessage  `json:"code"`
	Message   string           `json:"message"`
	Session   string           `json:"session"`
	EndReason string           `json:"end_reason"`
}

type sessionResult interface {
	writeText(io.Writer) error
}

type sessionList struct {
	Sessions  []session.Session `json:"sessions"`
	Truncated bool              `json:"truncated"`
}

type sessionStatus struct{ *session.Session }

type sessionCancellation struct {
	Session   string `json:"session"`
	ExitCode  int    `json:"exit_code"`
	EndReason string `json:"end_reason"`
}

func addSessionCommands(parent *cobra.Command, resultFormat *string) {
	for _, c := range []sessionCommand{
		{"list <pool>", "List sessions in a local pool", listSessionsOp, cobra.ExactArgs(1)},
		{"status <pool> [<session>]", "Show a pool session's status", sessionStatusOp, statusArgs},
		{"cancel <pool> <session>", "Cancel a pool session", cancelSessionOp, cobra.ExactArgs(2)},
	} {
		command := &cobra.Command{
			Use:          c.use,
			Short:        c.short,
			Args:         c.args,
			SilenceUsage: true,
			RunE: func(cmd *cobra.Command, args []string) error {
				return c.run(cmd, args, *resultFormat)
			},
		}
		if c.op == sessionStatusOp {
			addRequestIDFlag(command)
		}
		parent.AddCommand(command)
	}
}

func addRequestIDFlag(cmd *cobra.Command) {
	cmd.Flags().String(requestIDFlag, "",
		"Look up the request ID passed to pool run instead of a session ID")
}

func statusArgs(cmd *cobra.Command, args []string) error {
	if !cmd.Flags().Changed(requestIDFlag) {
		return cobra.ExactArgs(2)(cmd, args)
	}
	if len(args) > 1 {
		return errors.New("specify either a session ID or --request-id, not both")
	}
	if cmd.Flags().Lookup(requestIDFlag).Value.String() == "" {
		return errors.New("--request-id must not be empty")
	}
	return cobra.ExactArgs(1)(cmd, args)
}

func requestForSession(cmd *cobra.Command, args []string, op string) sessionRequest {
	req := sessionRequest{Version: 1, Op: op}
	if len(args) == 2 {
		req.Session = args[1]
	} else if op == sessionStatusOp {
		req.RequestID = cmd.Flags().Lookup(requestIDFlag).Value.String()
	}
	return req
}

func (c sessionCommand) run(cmd *cobra.Command, args []string, format string) error {
	mode, err := output.ResolveMode(format)
	if err != nil {
		return err
	}
	req := requestForSession(cmd, args, c.op)
	reply, err := queryPoolSession(cmd.Context(), args[0], req)
	if err != nil {
		return err
	}
	result, err := reply.result(cmd.Name(), req)
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	if mode == output.ModeJSON {
		return json.NewEncoder(w).Encode(result)
	}
	return result.writeText(w)
}

func queryPoolSession(ctx context.Context, pool string, req sessionRequest) (sessionReply, error) {
	root, err := poolRoot()
	if err != nil {
		return sessionReply{}, err
	}
	layout, err := session.NewLayout(root, pool)
	if err != nil {
		return sessionReply{}, err
	}
	wait := sessionQueryWait
	if req.Op == cancelSessionOp {
		wait = sessionCancelWait
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	return exchangeSessionRequest(ctx, layout.SocketPath(), req)
}

func exchangeSessionRequest(
	ctx context.Context,
	socket string,
	req sessionRequest,
) (sessionReply, error) {
	conn, err := (&net.Dialer{Timeout: runConnect}).DialContext(ctx, "unix", socket)
	if err != nil {
		return sessionReply{}, fmt.Errorf("connect to local pool: %w", err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return sessionReply{}, fmt.Errorf("write pool request: %w", err)
	}
	var reply sessionReply
	if err := json.NewDecoder(io.LimitReader(conn, maxSessionReply)).Decode(&reply); err != nil {
		return sessionReply{}, fmt.Errorf("read pool response: %w", err)
	}
	return reply, nil
}

func (r sessionReply) result(command string, req sessionRequest) (sessionResult, error) {
	if r.Type == poolErrorFrame {
		return nil, r.requestError(command)
	}
	expected := req.Op
	if req.Op == cancelSessionOp {
		expected = poolExitFrame
	}
	if r.Type != expected {
		return nil, fmt.Errorf("invalid pool %s response", command)
	}
	return r.payload(command, req.Session)
}

func (r sessionReply) requestError(command string) error {
	var code string
	if err := json.Unmarshal(r.Code, &code); err != nil || code == "" {
		return fmt.Errorf("invalid pool %s response", command)
	}
	return &clierr.CLIError{
		Code:    clierr.Code(code),
		Message: fmt.Sprintf("pool %s: %s: %s", command, code, r.Message),
	}
}

func (r sessionReply) payload(command, id string) (sessionResult, error) {
	switch r.Type {
	case listSessionsOp:
		if r.Sessions != nil {
			return r.sessionList, nil
		}
	case sessionStatusOp:
		if r.Record != nil {
			return sessionStatus{r.Record}, nil
		}
	case poolExitFrame:
		if r.Session == id {
			return r.cancellation(command)
		}
	}
	return nil, fmt.Errorf("invalid pool %s response", command)
}

func (r sessionReply) cancellation(command string) (sessionResult, error) {
	var code *int
	if err := json.Unmarshal(r.Code, &code); err != nil || code == nil {
		return nil, fmt.Errorf("invalid pool %s response", command)
	}
	return sessionCancellation{Session: r.Session, ExitCode: *code, EndReason: r.EndReason}, nil
}

func (l sessionList) writeText(w io.Writer) error {
	if len(l.Sessions) == 0 {
		_, err := fmt.Fprintln(w, "No sessions.")
		return err
	}
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "SESSION\tSTATE\tCREATED\tEND REASON\tEXIT")
	for _, row := range l.Sessions {
		exit := "-"
		if row.ExitCode != nil {
			exit = strconv.Itoa(*row.ExitCode)
		}
		_, _ = fmt.Fprintf(
			table,
			"%s\t%s\t%s\t%s\t%s\n",
			row.ID,
			row.State,
			row.Created.Format(time.RFC3339),
			cmp.Or(row.EndReason, "-"),
			exit,
		)
	}
	if err := table.Flush(); err != nil {
		return err
	}
	if l.Truncated {
		_, err := fmt.Fprintln(w, "List truncated by the pool.")
		return err
	}
	return nil
}

func (s sessionStatus) writeText(w io.Writer) error {
	if _, err := fmt.Fprintf(
		w,
		"Session: %s\nPool: %s\nState: %s\nCreated: %s\nUpdated: %s\n",
		s.ID,
		s.Pool,
		s.State,
		s.Created.Format(time.RFC3339),
		s.Updated.Format(time.RFC3339),
	); err != nil {
		return err
	}
	if !s.EndedAt.IsZero() {
		if _, err := fmt.Fprintln(w, "Ended:", s.EndedAt.Format(time.RFC3339)); err != nil {
			return err
		}
	}
	if s.EndReason != "" {
		if _, err := fmt.Fprintln(w, "End reason:", s.EndReason); err != nil {
			return err
		}
	}
	if s.ExitCode != nil {
		_, err := fmt.Fprintln(w, "Exit code:", *s.ExitCode)
		return err
	}
	return nil
}

func (c sessionCancellation) writeText(w io.Writer) error {
	_, err := fmt.Fprintf(w, "%s: %s (exit code %d)\n", c.Session, c.EndReason, c.ExitCode)
	return err
}
