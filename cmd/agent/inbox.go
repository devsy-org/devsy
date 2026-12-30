package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/spf13/cobra"
)

const (
	inboxWaiting = "waiting"
	inboxReview  = "review"
	inboxWorking = "working"
)

var inboxGroups = []string{inboxWaiting, inboxReview, inboxWorking}

type Inbox struct {
	Items       []InboxItem `json:"items"`
	Unreachable []string    `json:"unreachable"`
}

type InboxItem struct {
	Group      string           `json:"group"`
	Workspace  string           `json:"workspace"`
	Name       string           `json:"name"`
	Agent      string           `json:"agent,omitempty"`
	Task       string           `json:"task"`
	Status     agenttask.Status `json:"status"`
	Turn       int              `json:"turn"`
	Question   string           `json:"question,omitempty"`
	QuestionID string           `json:"questionId,omitempty"`
	Options    []string         `json:"options,omitempty"`
	Error      string           `json:"error,omitempty"`
	Files      int              `json:"files"`
	Added      int              `json:"added"`
	Removed    int              `json:"removed"`
}

func NewInboxCmd(global *flags.GlobalFlags) *cobra.Command {
	var group string
	cmd := &cobra.Command{
		Use:   "inbox [workspace]",
		Short: "Find agent questions, problems, changes to review and work in progress",
		Long: "Show the latest agent task in each workspace and earlier unanswered questions. " +
			"Use agent status for the full history. Workspaces that could not be checked " +
			"are listed separately. A failed lookup of a named workspace returns an error.",
		Example:           "  $ devsy inbox --group review\n  $ devsy inbox my-workspace --result-format json",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completion.WorkspaceCompleter(global),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed(names.Group) && group == "" {
				return errors.New("--group cannot be empty")
			}
			var workspace string
			if len(args) != 0 {
				workspace = args[0]
				if workspace == "" {
					return errors.New("workspace cannot be empty")
				}
			}
			return runInbox(cmd, global, workspace, group)
		},
	}
	cliflags.Add(
		cmd,
		cliflags.String(&group, names.Group, "", "Show only waiting, review or working tasks"),
	)
	_ = cmd.RegisterFlagCompletionFunc(names.Group,
		cobra.FixedCompletions(inboxGroups, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

func runInbox(cmd *cobra.Command, global *flags.GlobalFlags, workspace, group string) error {
	tasks, err := Open(global)
	if err != nil {
		return err
	}
	asJSON, err := tasks.client.jsonMode()
	if err != nil {
		return err
	}
	inbox, err := tasks.Inbox(cmd.Context(), workspace, group)
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(cmd.OutOrStdout(), inbox)
	}
	return tasks.client.writeInbox(cmd.OutOrStdout(), inbox)
}

func (t *Tasks) Inbox(ctx context.Context, workspace, group string) (Inbox, error) {
	if group != "" && !slices.Contains(inboxGroups, group) {
		return Inbox{}, errors.New("group must be waiting, review or working")
	}
	if strings.HasPrefix(workspace, "-") {
		return Inbox{}, fmt.Errorf("invalid workspace %q", workspace)
	}
	views, err := t.Status(ctx, TaskRef{Workspace: workspace})
	if err != nil {
		return Inbox{}, err
	}
	if err := ctx.Err(); err != nil {
		return Inbox{}, err
	}
	return selectInbox(views, group), nil
}

func selectInbox(views []View, filter string) Inbox {
	out := Inbox{Items: []InboxItem{}, Unreachable: []string{}}
	seen := make(map[string]bool)
	for _, v := range views {
		if v.State == nil {
			out.Unreachable = append(out.Unreachable, v.Workspace)
			continue
		}
		if seen[v.Workspace] && v.Status != agenttask.StatusWaiting {
			continue
		}
		seen[v.Workspace] = true
		group := taskGroup(v.State)
		if group == "" || filter != "" && group != filter {
			continue
		}
		out.Items = append(out.Items, InboxItem{
			Group: group, Workspace: v.Workspace, Name: v.Name, Agent: v.Agent,
			Task: v.Task, Status: v.Status, Turn: v.Turn, Error: v.Error,
			Question: v.Question, QuestionID: v.QuestionID, Options: v.Options,
			Files: v.Files, Added: v.Added, Removed: v.Removed,
		})
	}
	return out
}

func taskGroup(state *agenttask.State) string {
	if state.Discarded {
		return ""
	}
	switch state.Status {
	case agenttask.StatusWaiting,
		agenttask.StatusFailed,
		agenttask.StatusNoLogin,
		agenttask.StatusInterrupted:
		return inboxWaiting
	case agenttask.StatusRunning:
		return inboxWorking
	case agenttask.StatusDone:
		if !state.Kept && state.Files > 0 {
			return inboxReview
		}
	case agenttask.StatusStopped:
	}
	return ""
}

func (c *client) writeInbox(w io.Writer, inbox Inbox) error {
	var text strings.Builder
	c.writeGroup(&text, inbox.Items, inboxWaiting, "Waiting on you")
	c.writeGroup(&text, inbox.Items, inboxReview, "Ready to review")
	c.writeGroup(&text, inbox.Items, inboxWorking, "Working")
	if len(inbox.Items) == 0 {
		text.WriteString("No matching agent tasks in checked workspaces.\n")
	}
	if len(inbox.Unreachable) > 0 {
		fmt.Fprintln(&text, "Not checked:", strings.Join(inbox.Unreachable, ", "))
	}
	_, err := io.WriteString(w, batch.Printable(text.String()))
	return err
}

func (c *client) writeGroup(text *strings.Builder, items []InboxItem, group, heading string) {
	for i := range items {
		item := &items[i]
		if item.Group != group {
			continue
		}
		if heading != "" {
			fmt.Fprintln(text, heading)
			heading = ""
		}
		fmt.Fprintf(text, "  %s / %s  %s\n", item.Workspace, item.Name, item.summary())
		switch {
		case item.Status == agenttask.StatusWaiting:
			fmt.Fprintln(text, "    "+c.answerHint(item.Workspace, item.Name, item.QuestionID))
		case item.Group == inboxReview:
			fmt.Fprintln(text, "    "+c.reviewCommand(item.Workspace, item.Name))
		}
	}
}

func (item *InboxItem) summary() string {
	detail := item.Task
	switch {
	case item.Status == agenttask.StatusWaiting && item.Question != "":
		detail = item.Question
	case item.Error != "":
		detail = item.Error
	case item.Group == inboxReview:
		return fmt.Sprintf("+%d -%d", item.Added, item.Removed)
	}
	return string(item.Status) + ": " + strings.Join(strings.Fields(detail), " ")
}
