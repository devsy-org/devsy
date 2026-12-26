package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/devsy-org/devsy/internal/workspacejournal"
	"github.com/devsy-org/devsy/pkg/config"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

type EventsCmd struct {
	*flags.GlobalFlags
	Limit   int
	Timings bool
}

func NewEventsCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &EventsCmd{GlobalFlags: globalFlags, Limit: workspacejournal.DefaultLimit}
	eventsCmd := &cobra.Command{
		Use:               "events [flags] [workspace-path|workspace-name]",
		Short:             "Show workspace operation events",
		RunE:              func(c *cobra.Command, args []string) error { return cmd.execute(c.Context(), args) },
		ValidArgsFunction: completion.WorkspaceCompleter(cmd.GlobalFlags),
	}
	cliflags.Add(
		eventsCmd,
		cliflags.Int(
			&cmd.Limit,
			"limit",
			workspacejournal.DefaultLimit,
			"Maximum number of recent events",
		),
		cliflags.Bool(
			&cmd.Timings,
			"timings",
			false,
			"Show how long each step of the latest operation took",
		),
	)
	return eventsCmd
}

func (cmd *EventsCmd) execute(ctx context.Context, args []string) error {
	cfg, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}
	client, err := workspace2.Get(
		ctx,
		workspace2.GetOptions{DevsyConfig: cfg, Args: args, Owner: cmd.Owner},
	)
	if err != nil {
		return err
	}
	dir, err := workspacejournal.DefaultDir()
	if err != nil {
		return err
	}
	limit := cmd.Limit
	if cmd.Timings {
		limit = workspacejournal.MaxLimit
	}
	events, err := workspacejournal.Read(dir, client.Workspace(), limit)
	if err != nil {
		return err
	}
	if cmd.Timings {
		return cmd.printTimings(events)
	}
	return cmd.print(events)
}

func (cmd *EventsCmd) printTimings(events []workspacejournal.Event) error {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	run, found := workspacejournal.LastRun(events)
	if mode == output.ModeJSON {
		result := struct {
			SchemaVersion int                   `json:"schemaVersion"`
			Run           *workspacejournal.Run `json:"run,omitempty"`
		}{SchemaVersion: workspacejournal.SchemaVersion}
		if found {
			result.Run = &run
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	var rows [][]string
	if found {
		rows = timingRows(run)
	}
	table.Print([]string{"Step", "State", "Duration"}, rows)
	return nil
}

func timingRows(run workspacejournal.Run) [][]string {
	rows := make([][]string, 0, len(run.Steps)+1)
	for _, step := range run.Steps {
		name := strings.Repeat("  ", step.Depth) + string(step.Phase)
		if step.Step != "" {
			name += " (" + step.Step + ")"
		}
		rows = append(rows, []string{name, string(step.State), formatElapsed(step.DurationMillis)})
	}
	return append(rows, []string{"total", "", formatElapsed(run.DurationMillis)})
}

func formatElapsed(milliseconds int64) string {
	return (time.Duration(milliseconds) * time.Millisecond).String()
}

func (cmd *EventsCmd) print(events []workspacejournal.Event) error {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	if mode == output.ModeJSON {
		return json.NewEncoder(os.Stdout).Encode(struct {
			SchemaVersion int                      `json:"schemaVersion"`
			Events        []workspacejournal.Event `json:"events"`
		}{workspacejournal.SchemaVersion, events})
	}
	printEvents(events)
	return nil
}

func printEvents(events []workspacejournal.Event) {
	rows := make([][]string, 0, len(events))
	for _, event := range events {
		message := ""
		if event.Error != nil {
			message = event.Error.Message
		}
		rows = append(rows, []string{
			event.Timestamp.Format("2006-01-02 15:04:05Z07:00"),
			string(event.Phase),
			string(event.State),
			timeDuration(event.DurationMillis),
			message,
		})
	}
	table.Print([]string{"Time", "Phase", "State", "Duration", "Error"}, rows)
}

func timeDuration(milliseconds int64) string {
	if milliseconds == 0 {
		return "-"
	}
	return fmt.Sprintf("%dms", milliseconds)
}
