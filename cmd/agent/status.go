package agent

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

func describe(state *agenttask.State) string {
	text := string(state.Status)
	switch {
	case state.Status == agenttask.StatusWaiting && state.Question != "":
		text += ": " + state.Question
		if len(state.Options) > 0 {
			text += " [" + strings.Join(state.Options, " / ") + "]"
		}
	case state.Error != "":
		text += ": " + state.Error
	}
	return batch.Printable(text)
}

func (c *client) hint(ws string, state *agenttask.State) string {
	switch state.Status {
	case agenttask.StatusWaiting:
		return c.answerHint(ws, state.Name, state.QuestionID)
	case agenttask.StatusInterrupted, agenttask.StatusStopped, agenttask.StatusFailed:
		return "run it again with: devsy agent resume " + namedTaskFlags(
			ws,
			state,
		) + c.contextFlag()
	case agenttask.StatusNoLogin:
		return "sign in and run again: devsy agent resume " + namedTaskFlags(ws, state) +
			" " + names.Flag(names.PassEnv) + " NAME" + c.contextFlag()
	case agenttask.StatusDone:
		if taskGroup(state) == inboxReview {
			return "review with: " + c.reviewCommand(ws, state.Name)
		}
	case agenttask.StatusRunning:
	}
	return ""
}

func namedTaskFlags(ws string, state *agenttask.State) string {
	return shellescape.Quote(ws) + " " + shellescape.Quote(names.FlagValue(names.Name, state.Name))
}

func (c *client) contextFlag() string {
	if c.context == "" {
		return ""
	}
	return " " + shellescape.Quote(names.FlagValue(names.Context, c.context))
}

func (c *client) answerHint(ws, task, question string) string {
	if question == "" {
		return "No question ID. Refresh the task before answering."
	}
	command := shellescape.QuoteCommand([]string{
		ws, names.FlagValue(names.Name, task),
		names.FlagValue(names.QuestionID, question),
	})
	return "answer with: devsy agent answer " + command + c.contextFlag() + ` "..."`
}

func (c *client) reviewCommand(ws, task string) string {
	return "devsy agent review " + shellescape.QuoteCommand([]string{ws, task}) + c.contextFlag()
}

type View struct {
	Workspace string `json:"workspace"`
	*agenttask.State
	Unreachable string `json:"unreachable,omitempty"`
	DeliveredTo string `json:"deliveredTo,omitempty"`
}

func newStatusCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:     "status [workspace] [task]",
		Aliases: []string{"list", "ls"},
		Short:   "Show agent tasks in one workspace, or in all of them",
		Args:    cobra.MaximumNArgs(2),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			c, err := newClient(globalFlags)
			if err != nil {
				return err
			}
			views, err := c.views(cobraCmd.Context(), args)
			if err != nil {
				return err
			}
			return c.print(os.Stdout, views)
		},
	}
}

func (c *client) views(ctx context.Context, args []string) ([]View, error) {
	switch len(args) {
	case 0:
		return c.everywhere(ctx)
	case 1:
		states, err := c.list(ctx, args[0])
		return wrap(args[0], states), err
	}
	state, err := c.named(ctx, args[0], "status", args[1])
	if err != nil {
		return nil, err
	}
	return []View{{Workspace: args[0], State: state}}, nil
}

func (c *client) everywhere(ctx context.Context) ([]View, error) {
	all, err := workspace.ListLocalWorkspaces(c.context, false)
	if err != nil {
		return nil, err
	}
	results := make([][]View, len(all))
	var wg sync.WaitGroup
	for i, ws := range all {
		wg.Go(func() {
			states, err := c.list(ctx, ws.ID)
			if err != nil {
				results[i] = []View{{Workspace: ws.ID, Unreachable: err.Error()}}
				return
			}
			results[i] = wrap(ws.ID, states)
		})
	}
	wg.Wait()
	views := []View{}
	for _, result := range results {
		views = append(views, result...)
	}
	return views, nil
}

func wrap(ws string, states []*agenttask.State) []View {
	views := make([]View, 0, len(states))
	for _, state := range states {
		views = append(views, View{Workspace: ws, State: state})
	}
	return views
}

func (c *client) print(w io.Writer, views []View) error {
	isJSON, err := c.jsonMode()
	if err != nil {
		return err
	}
	if isJSON {
		return printJSON(w, views)
	}
	rows, notes := c.summarise(views)
	text := "No agent tasks."
	if len(rows) > 0 {
		text = strings.TrimRight(table.Render(
			[]string{"Workspace", "Task", "Agent", "State", "Changes", "Time", "Last output"},
			rows), "\n")
	}
	_, err = fmt.Fprintln(w, strings.Join(append([]string{text}, notes...), "\n"))
	return err
}

func (c *client) summarise(views []View) (rows [][]string, notes []string) {
	var skipped []string
	latest := map[string]bool{}
	for _, view := range views {
		if view.State == nil {
			skipped = append(skipped, view.Workspace)
			continue
		}
		rows = append(rows, []string{
			view.Workspace, batch.Printable(view.Name), batch.Printable(view.Agent),
			batch.Printable(string(view.Status)), changes(view.State),
			age(view.State), batch.Printable(note(view.State)),
		})
		if !latest[view.Workspace] || view.Status == agenttask.StatusWaiting {
			if next := c.hint(view.Workspace, view.State); next != "" {
				notes = append(notes, batch.Printable(view.Name+": "+next))
			}
		}
		latest[view.Workspace] = true
	}
	if len(skipped) > 0 {
		notes = append(notes,
			"Not running or not reachable, so not checked: "+strings.Join(skipped, ", "))
	}
	return rows, notes
}

func changes(state *agenttask.State) string {
	switch {
	case state.Discarded:
		return "discarded"
	case state.Active() || state.BaseTree == "":
		return "-"
	case state.Files == 0:
		return "none"
	}
	unit := "files"
	if state.Files == 1 {
		unit = "file"
	}
	text := fmt.Sprintf("%d %s +%d -%d", state.Files, unit, state.Added, state.Removed)
	if state.Kept {
		text += ", kept"
	}
	return text
}

func age(state *agenttask.State) string {
	if state.Active() {
		return time.Since(state.Started).Round(time.Second).String()
	}
	return (time.Duration(state.AgentSeconds) * time.Second).String()
}

func note(state *agenttask.State) string {
	switch {
	case state.Status == agenttask.StatusWaiting && state.Question != "":
		return state.Question
	case state.Error != "" && state.Status != agenttask.StatusFailed:
		return state.Error
	}
	return state.LastOutput
}
