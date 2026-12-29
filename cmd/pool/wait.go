package pool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"time"

	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/spf13/cobra"
)

const (
	waitCommandName     = "wait"
	sessionPollInterval = time.Second
)

func newWaitCmd(resultFormat *string) *cobra.Command {
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:          waitCommandName + " <pool> [<session>]",
		Short:        "Wait for a pool session's outcome",
		Args:         statusArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWait(cmd, args, *resultFormat, timeout)
		},
	}
	addRequestIDFlag(cmd)
	cliflags.Add(cmd, cliflags.Duration(&timeout, names.Timeout, 0,
		"Longest time to wait; 0 means no limit"))
	return cmd
}

func runWait(cmd *cobra.Command, args []string, format string, timeout time.Duration) error {
	if timeout < 0 {
		return fmt.Errorf("%s cannot be negative", names.Flag(names.Timeout))
	}
	mode, err := output.ResolveMode(format)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
	defer stop()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	record, err := waitForOutcome(ctx, args[0], requestForSession(cmd, args, sessionStatusOp))
	if err != nil {
		return err
	}
	result := sessionStatus{record}
	if mode == output.ModeJSON {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	}
	return result.writeText(cmd.OutOrStdout())
}

func waitForOutcome(
	ctx context.Context,
	pool string,
	req sessionRequest,
) (*session.Session, error) {
	for {
		record, err := querySessionRecord(ctx, pool, req)
		switch {
		case err != nil:
			if ctx.Err() == nil {
				return nil, err
			}
		case sessionEnded(record):
			return record, nil
		case req.RequestID != "":
			req.Session = record.ID
			req.RequestID = ""
		}
		select {
		case <-ctx.Done():
			return nil, waitContextError(ctx, req)
		case <-time.After(sessionPollInterval):
		}
	}
}

func waitContextError(ctx context.Context, req sessionRequest) error {
	if req.RequestID != "" {
		return fmt.Errorf("wait for request ID %s: %w", req.RequestID, ctx.Err())
	}
	return fmt.Errorf("wait for session %s: %w", req.Session, ctx.Err())
}

func querySessionRecord(
	ctx context.Context,
	pool string,
	req sessionRequest,
) (*session.Session, error) {
	reply, err := queryPoolSession(ctx, pool, req)
	if err != nil {
		return nil, err
	}
	if _, err := reply.result(waitCommandName, req); err != nil {
		return nil, err
	}
	return reply.Record, nil
}

func sessionEnded(s *session.Session) bool {
	if s.EndReason != "" {
		return true
	}
	switch s.State {
	case session.StateFailed, session.StateReclaiming,
		session.StateOrphaned, session.StateDeleted:
		return true
	default:
		return false
	}
}
