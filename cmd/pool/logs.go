package pool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/signal"

	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

const logsOp = "logs"

func newLogsCmd() *cobra.Command {
	var patch string
	cmd := &cobra.Command{
		Use:   "logs <pool> [<session>]",
		Short: "Show a pool job's output and exit with its exit code",
		Long: "Show a pool job's output. A running job is followed until it ends, and stopping\n" +
			"this command leaves it running. Output of an ended job is kept for detached jobs.",
		Args:         statusArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			req := sessionRequest{Version: 1, Op: logsOp}
			if len(args) == 2 {
				req.Session = args[1]
			} else {
				req.RequestID = cmd.Flags().Lookup(requestIDFlag).Value.String()
			}
			out := newRunOutput(cmd)
			out.patch = &patchFile{path: patch}
			return readLogs(ctx, args[0], req, out)
		},
	}
	addRequestIDFlag(cmd)
	cmd.Flags().StringVar(&patch, "patch", "",
		"Write the job's file changes to this file, for use with git apply")
	return cmd
}

func readLogs(ctx context.Context, pool string, req sessionRequest, out runOutput) error {
	root, err := poolRoot()
	if err != nil {
		return err
	}
	layout, err := session.NewLayout(root, pool)
	if err != nil {
		return err
	}
	line, err := json.Marshal(req)
	if err != nil {
		return err
	}
	conn, closeConn, err := sendRequest(ctx, layout.SocketPath(), line)
	if err != nil {
		return err
	}
	defer closeConn()
	err = out.readFrames(conn)
	if errors.Is(ctx.Err(), context.Canceled) {
		return &workspace.CommandExitError{Code: interruptCode}
	}
	return out.patch.save(err)
}
