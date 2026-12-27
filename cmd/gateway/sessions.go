package gateway

import (
	"fmt"
	"io"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/spf13/cobra"
)

type sessionsCmd struct{ base }

func newSessionsCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	c := &sessionsCmd{base{globalFlags}}

	return &cobra.Command{
		Use:   "sessions",
		Short: "List live connections",
		Args:  cobra.NoArgs,
		RunE:  func(cobraCmd *cobra.Command, _ []string) error { return c.run(cobraCmd) },
	}
}

func (c *sessionsCmd) run(cmd *cobra.Command) error {
	ctl, err := c.controller()
	if err != nil {
		return err
	}
	ctx, cancel := contextWithTimeout(cmd)
	defer cancel()
	conns, err := ctl.Connections(ctx)
	if err != nil {
		return err
	}
	if conns == nil {
		conns = []gateway.ConnInfo{}
	}

	return c.render(cmd, conns, func(w io.Writer) { printSessions(w, conns) })
}

func printSessions(w io.Writer, conns []gateway.ConnInfo) {
	if len(conns) == 0 {
		_, _ = fmt.Fprintln(w, "No live connections.")

		return
	}
	rows := make([][]string, 0, len(conns))
	for _, cn := range conns {
		rows = append(rows, []string{
			cn.ID, cn.GrantID, cn.Context + "/" + cn.WorkspaceUID, cn.Fingerprint,
			cn.RemoteAddress, cn.Phase, cn.StartedAt.Format(time.RFC3339),
		})
	}
	_, _ = fmt.Fprintln(w, table.Render(
		[]string{"ID", "Grant", "Workspace UID", "Key", "Remote", "Phase", "Started"}, rows))
}

type disconnectCmd struct{ base }

func newDisconnectCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	c := &disconnectCmd{base{globalFlags}}

	return &cobra.Command{
		Use:   "disconnect CONNECTION_ID",
		Short: "Close one live connection",
		Long: `Close one live connection. This ends the SSH transport and its final server.
It does not stop a process a guest already started inside the container, and it
does not revoke the grant: the same key can connect again.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return c.run(cobraCmd, args[0])
		},
	}
}

// DisconnectResult is the stable output form of `gateway disconnect`.
type DisconnectResult struct {
	ConnectionID string `json:"connectionId"`
	Closed       bool   `json:"closed"`
}

func (c *disconnectCmd) run(cmd *cobra.Command, id string) error {
	ctl, err := c.controller()
	if err != nil {
		return err
	}
	ctx, cancel := contextWithTimeout(cmd)
	defer cancel()
	if err := ctl.Disconnect(ctx, id); err != nil {
		return err
	}
	res := DisconnectResult{ConnectionID: id, Closed: true}

	return c.render(cmd, res, func(w io.Writer) {
		_, _ = fmt.Fprintf(
			w,
			"Disconnected %s. Processes it started in the container keep running.\n",
			id,
		)
	})
}
