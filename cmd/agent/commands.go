package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/batch"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/spf13/cobra"
)

func taskArg(args []string) string {
	if len(args) > 1 {
		return args[1]
	}
	return ""
}

func newLogsCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	var follow bool
	var tail int
	c := &cobra.Command{
		Use:   "logs <workspace> [task]",
		Short: "Show an agent task's output (the latest task by default)",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			c, err := newClient(globalFlags)
			if err != nil {
				return err
			}
			target := [2]string{args[0], taskArg(args)}
			return c.logs(cobraCmd.Context(), target, logsOptions{follow: follow, tail: tail})
		},
	}
	cliflags.Add(c,
		cliflags.Bool(&follow, names.Follow, false,
			"Keep showing output until the agent stops, through lost connections").Shorthand("f"),
		cliflags.Int(&tail, names.Tail, 0, "Start with only the last N lines of output"),
	)
	return c
}

type logsOptions struct {
	follow bool
	tail   int
}

func (c *client) logs(ctx context.Context, target [2]string, options logsOptions) error {
	switch {
	case options.tail < 0:
		return errors.New("--tail takes a number of lines above zero")
	case options.tail == 0 && options.follow:
		return c.watch(ctx, target[0], target[1], os.Stdout)
	case options.tail == 0:
		_, err := c.follow(ctx, target, os.Stdout, false)
		return err
	}
	f, err := c.tail(ctx, target, options, os.Stdout)
	if err != nil || !options.follow {
		return err
	}
	f.out, f.untilDone = os.Stdout, true
	return watchFollower(ctx, f, nil)
}

func newWaitCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "wait <workspace> [task]",
		Short: "Wait until an agent task stops; exits 0 only when it finished",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			if timeout < 0 {
				return fmt.Errorf("%s cannot be negative", names.Flag(names.Timeout))
			}
			c, err := newClient(globalFlags)
			if err != nil {
				return err
			}
			target := [2]string{args[0], taskArg(args)}
			return c.wait(cobraCmd.Context(), target, timeout, cobraCmd.OutOrStdout())
		},
	}
	cliflags.Add(cmd, cliflags.Duration(&timeout, names.Timeout, 0,
		"Stop waiting after this duration without stopping the agent (0 means no limit)"))
	return cmd
}

func (c *client) wait(
	ctx context.Context,
	target [2]string,
	timeout time.Duration,
	out io.Writer,
) error {
	isJSON, err := c.jsonMode()
	if err != nil {
		return err
	}
	if !isJSON {
		out = nil
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	err = watchFollower(ctx, c.follower(target, nil, true), out)
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("stopped waiting for the task in %s without stopping the agent: %w",
			target[0], err)
	}
	return err
}

func newAnswerCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return continueCmd(globalFlags, "answer <workspace> <text>",
		"Answer an agent's question, or give a finished agent a follow-up", 2)
}

func newResumeCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return continueCmd(globalFlags, "resume <workspace>",
		"Run a stopped, interrupted or failed agent task again in the same folder", 1)
}

func continueCmd(globalFlags *flags.GlobalFlags, use, short string, count int) *cobra.Command {
	var name string
	var passEnv []string
	var follow bool
	var questionID string
	c := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(count),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			env, err := batch.PassedEnv(passEnv)
			if err != nil {
				return err
			}
			c, err := newClient(globalFlags)
			if err != nil {
				return err
			}
			if _, err := c.heldKeys(args[0], passEnv); err != nil {
				return err
			}
			request := agenttask.Request{Name: name, Env: env, QuestionID: questionID}
			if count > 1 {
				if err := checkAnswer(args[1]); err != nil {
					return err
				}
				request.Answer = args[1]
			}
			state, err := c.request(cobraCmd.Context(), args[0], "continue", request)
			if err != nil {
				return err
			}
			if follow {
				return c.watch(cobraCmd.Context(), args[0], state.Name, os.Stdout)
			}
			return c.started(args[0], state)
		},
	}
	cliflags.Add(c,
		cliflags.String(&name, names.Name, "", "Task name (default: the latest task)"),
		cliflags.StringArray(&passEnv, names.PassEnv, nil,
			"Host environment variable the agent receives; its value is not saved"),
		cliflags.Bool(&follow, names.Follow, false, "Stay and show the agent's output"),
	)
	if count > 1 {
		cliflags.Add(c, cliflags.String(&questionID, names.QuestionID, "",
			"Only answer if the task still asks this question"))
	}
	return c
}

func checkAnswer(answer string) error {
	if strings.TrimSpace(answer) == "" {
		return errors.New("the answer is empty")
	}
	return nil
}

func newStopCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "stop <workspace> [task]",
		Short: "Stop a running agent task, or drop its question; its edits so far stay",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(globalFlags)
			if err != nil {
				return err
			}
			state, err := c.named(cmd.Context(), args[0], "stop", taskArg(args))
			if err != nil {
				return err
			}
			return c.print(os.Stdout, []View{{Workspace: args[0], State: state}})
		},
	}
}

func newDiscardCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	var reviewID string
	c := &cobra.Command{
		Use:   "discard <workspace> [task]",
		Short: "Return the folder to how it was when the task started; the result is kept under a git ref",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref := TaskRef{Workspace: args[0], Name: taskArg(args)}
			if cmd.Flags().Changed(names.ReviewID) {
				if strings.TrimSpace(reviewID) == "" {
					return errors.New("--review-id cannot be empty")
				}
				if ref.Name == "" {
					return errors.New("--review-id requires a task name")
				}
			}
			c, err := newClient(globalFlags)
			if err != nil {
				return err
			}
			return c.discard(cmd.Context(), ref, reviewID)
		},
	}
	cliflags.Add(c, cliflags.String(&reviewID, names.ReviewID, "",
		"Discard only the named task and change shown by agent review"))
	return c
}

func newReviewCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "review <workspace> <task>",
		Short: "Show a task's diff and the review ID for keeping or discarding exactly that change",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			tasks, err := Open(globalFlags)
			if err != nil {
				return err
			}
			ref := TaskRef{Workspace: args[0], Name: args[1]}
			review, err := tasks.Review(cmd.Context(), ref)
			if err != nil {
				return err
			}
			return tasks.client.printReview(cmd.Context(), cmd.OutOrStdout(), ref.Workspace, review)
		},
	}
}

func (c *client) printReview(
	ctx context.Context,
	out io.Writer,
	ws string,
	review *agenttask.Review,
) error {
	isJSON, err := c.jsonMode()
	if err != nil {
		return err
	}
	if isJSON {
		return printJSON(out, review)
	}
	if review.ID == "" {
		_, err = fmt.Fprintf(out, "%s\nDiff truncated. No review ID available.\n", review.Diff)
		return err
	}
	if _, err = fmt.Fprintf(out, "%s\nReview ID: %s\n", review.Diff, review.ID); err != nil {
		return err
	}
	if review.Diff == "" || taskGroup(review.State) != inboxReview {
		return nil
	}
	return c.reviewOptions(ctx, out, ws, review)
}

func (c *client) reviewOptions(
	ctx context.Context,
	out io.Writer,
	ws string,
	review *agenttask.Review,
) error {
	states, err := c.list(ctx, ws)
	if err != nil || len(states) == 0 || !sameReviewTask(states[0], review.State) {
		_, err = fmt.Fprintln(
			out,
			"Could not confirm this is the newest change. Check devsy inbox before deciding.",
		)
		return err
	}
	command := func(verb string) string {
		return shellescape.QuoteCommand([]string{
			"devsy",
			"agent",
			verb,
			ws,
			review.State.Name,
			names.FlagValue(names.ReviewID, review.ID),
		}) + c.contextFlag()
	}
	_, err = fmt.Fprintf(
		out,
		"Keep this change: %s\nOr undo all edits since the task started: %s\n",
		command("keep"),
		command("discard"),
	)
	return err
}

func sameReviewTask(current, shown *agenttask.State) bool {
	return current != nil && current.Name == shown.Name && current.Created.Equal(shown.Created) &&
		current.Turn == shown.Turn && taskGroup(current) == inboxReview
}

func newKeepCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	var request KeepRequest
	c := &cobra.Command{
		Use:   "keep <workspace> [task]",
		Short: "Mark a task's result as kept and record it as a commit, optionally on a new branch",
		Long: `Mark a task's result as kept and record it as one commit.

With --branch the commit also becomes a new branch. When the workspace does not
work in your own folder (a remote machine, or a workspace made from a git URL),
the branch is also brought to your local repository, where 'devsy branch merge' can
take it. Nothing is checked out and an existing branch is never changed.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			if cobraCmd.Flags().Changed(names.ReviewID) &&
				strings.TrimSpace(request.ReviewID) == "" {
				return errors.New("--review-id cannot be empty")
			}
			c, err := newClient(globalFlags)
			if err != nil {
				return err
			}
			request.TaskRef = TaskRef{Workspace: args[0], Name: taskArg(args)}
			return c.keep(cobraCmd.Context(), request)
		},
	}
	cliflags.Add(c,
		cliflags.String(&request.ReviewID, names.ReviewID, "",
			"Keep only the task and change shown by agent review"),
		cliflags.String(&request.Branch, names.Branch, "",
			"Keep the result as this branch in the workspace and bring a copy to this machine"),
		cliflags.String(&request.Source, names.Source, "",
			"Local Git repository that receives the branch (default: the current repository if it "+
				"holds the start commit, otherwise Devsy's repository for the workspace origin)"),
	)
	return c
}

func newDiffCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	var stat bool
	c := &cobra.Command{
		Use:   "diff <workspace> [task]",
		Short: "Show what changed in the folder since the task started",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			c, err := newClient(globalFlags)
			if err != nil {
				return err
			}
			var options []string
			if stat {
				options = []string{"--stat"}
			}
			target := [2]string{args[0], taskArg(args)}
			return c.diff(cobraCmd.Context(), target, os.Stdout, options...)
		},
	}
	c.Flags().BoolVar(&stat, "stat", false, "Summarise the change per file")
	return c
}

func (c *client) diff(
	ctx context.Context, target [2]string, out io.Writer, options ...string,
) error {
	diff := call{workspace: target[0], args: append([]string{"diff"}, options...)}
	if target[1] != "" {
		diff.args = append(diff.args, target[1])
	}
	return c.raw(ctx, diff, out)
}
