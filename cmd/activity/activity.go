package activity

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/activity"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/spf13/cobra"
)

func NewActivityCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	command := &cobra.Command{
		Use:   "activity",
		Short: "See what happened in your workspaces",
	}
	command.AddCommand(newListCmd(globalFlags))
	return command
}

func newListCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	var query activity.Query
	list := &cobra.Command{
		Use:   "list",
		Short: "List workspace starts, stops, deletions and commands on this computer",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			mode, err := output.ResolveMode(globalFlags.ResultFormat)
			if err != nil {
				return err
			}
			store, err := activity.DefaultStore()
			if err != nil {
				return err
			}
			return write(cobraCmd.OutOrStdout(), store, query, mode)
		},
	}
	cliflags.Add(list,
		cliflags.Int(&query.Limit, "limit", 0, "At most this many events, or all of them at 0"),
		cliflags.String(&query.Workspace, "workspace", "", "Only events of this workspace"),
	)
	list.Flags().Uint64Var(&query.After, "after", 0,
		"Only events with a sequence number above this one")
	return list
}

func write(out io.Writer, store *activity.Store, query activity.Query, mode string) error {
	page, err := store.Read(query)
	if err != nil {
		return err
	}
	if mode == output.ModeJSON {
		return json.NewEncoder(out).Encode(page)
	}
	for _, event := range page.Events {
		_, err := fmt.Fprintf(out, "%d  %s  %-16s  %-20s  %s  %s\n",
			event.Seq, event.Time.Local().Format(time.DateTime), event.Kind,
			event.Workspace.Name, event.Outcome, event.Detail.Program)
		if err != nil {
			return err
		}
	}
	return nil
}
