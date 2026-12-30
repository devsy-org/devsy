package inworkspace

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/devsy-org/devsy/internal/agenttask"
	agentd "github.com/devsy-org/devsy/internal/daemon/agent"
	"github.com/spf13/cobra"
)

func NewAgentTaskCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent-task",
		Short: "Runs coding agents in the background of this workspace (experimental)",
	}
	cmd.AddCommand(
		agentTaskRequestCmd("start", agenttask.Store.Start),
		agentTaskRequestCmd("continue", agenttask.Store.Continue),
		agentTaskRequestCmd(agenttask.GuardedContinue, agenttask.Store.ContinueGuarded),
		agentTaskSuperviseCmd(),
		agentTaskStatusCmd(),
		agentTaskPollCmd(),
		agentTaskNamedCmd("stop", agenttask.Store.Stop),
		agentTaskNamedCmd("discard", agenttask.Store.Discard),
		agentTaskDiscardReviewedCmd(),
		agentTaskReviewCmd(),
		agentTaskKeepCmd(),
		agentTaskBundleCmd(),
		agentTaskDiffCmd(),
	)
	return cmd
}

func agentTaskStore(ctx context.Context) (agenttask.Store, error) {
	dir, err := os.Getwd()
	if err != nil {
		return agenttask.Store{}, err
	}
	return agenttask.ResolveStore(ctx, dir)
}

func agentTaskReply(reply agenttask.Reply, err error) error {
	if err != nil {
		reply = agenttask.Reply{Error: err.Error()}
	}
	return agenttask.WriteReply(os.Stdout, reply)
}

func optionalName(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

func agentTaskRequestCmd(
	use string,
	run func(agenttask.Store, context.Context, agenttask.Request) (*agenttask.State, error),
) *cobra.Command {
	return &cobra.Command{
		Use:  use,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			request, err := agenttask.DecodeRequest(os.Stdin)
			if err != nil {
				return agentTaskReply(agenttask.Reply{}, err)
			}
			store, err := agentTaskStore(c.Context())
			if err != nil {
				return agentTaskReply(agenttask.Reply{}, err)
			}
			state, err := run(store, c.Context(), request)
			return agentTaskReply(agenttask.Reply{State: state}, err)
		},
	}
}

func agentTaskNamedCmd(
	use string,
	run func(agenttask.Store, context.Context, string) (*agenttask.State, error),
) *cobra.Command {
	return &cobra.Command{
		Use:  use + " [name]",
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			store, err := agentTaskStore(c.Context())
			if err != nil {
				return agentTaskReply(agenttask.Reply{}, err)
			}
			state, err := run(store, c.Context(), optionalName(args))
			return agentTaskReply(agenttask.Reply{State: state}, err)
		},
	}
}

func agentTaskSuperviseCmd() *cobra.Command {
	return &cobra.Command{
		Use:  "supervise <name>",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			store, err := agentTaskStore(c.Context())
			if err != nil {
				return err
			}
			return agenttask.Supervisor{
				Store: store,
				Log:   os.Stderr,
				KeepAwake: func(ctx context.Context) (func(), error) {
					_, release, err := agentd.StartActivityWriter(
						ctx,
						agentd.DefaultActivityInterval,
					)
					return release, err
				},
			}.Run(c.Context(), args[0])
		},
	}
}

func agentTaskStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:  "status [name]",
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			store, err := agentTaskStore(c.Context())
			if err != nil {
				return agentTaskReply(agenttask.Reply{}, err)
			}
			if len(args) == 0 {
				tasks, err := store.List()
				return agentTaskReply(agenttask.Reply{Tasks: tasks}, err)
			}
			state, err := store.Observe(args[0])
			return agentTaskReply(agenttask.Reply{State: state}, err)
		},
	}
}

func agentTaskPollCmd() *cobra.Command {
	var offset int64
	var wait time.Duration
	cmd := &cobra.Command{
		Use:  "poll [name]",
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			store, err := agentTaskStore(c.Context())
			if err != nil {
				return agentTaskReply(agenttask.Reply{}, err)
			}
			poll, err := store.Poll(c.Context(), optionalName(args), offset, wait)
			return agentTaskReply(agenttask.Reply{Poll: poll}, err)
		},
	}
	cmd.Flags().Int64Var(&offset, "offset", 0, "Output already read, in bytes")
	cmd.Flags().DurationVar(&wait, "wait", 0, "How long to wait for new output")
	return cmd
}

func agentTaskDiscardReviewedCmd() *cobra.Command {
	var reviewID string
	cmd := &cobra.Command{
		Use:  agenttask.GuardedDiscard + " <name>",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			store, err := agentTaskStore(c.Context())
			if err != nil {
				return agentTaskReply(agenttask.Reply{}, err)
			}
			state, err := store.DiscardReviewed(c.Context(), args[0], reviewID)
			return agentTaskReply(agenttask.Reply{State: state}, err)
		},
	}
	cmd.Flags().StringVar(&reviewID, "review-id", "", "Discard only the reviewed task and tree")
	return cmd
}

func agentTaskReviewCmd() *cobra.Command {
	return &cobra.Command{
		Use:  "review <name>",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			store, err := agentTaskStore(c.Context())
			if err != nil {
				return agentTaskReply(agenttask.Reply{}, err)
			}
			review, err := store.Review(c.Context(), args[0])
			return agentTaskReply(agenttask.Reply{Review: review}, err)
		},
	}
}

func agentTaskKeepCmd() *cobra.Command {
	var opts agenttask.KeepOptions
	cmd := &cobra.Command{
		Use:  "keep [name]",
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			store, err := agentTaskStore(c.Context())
			if err != nil {
				return agentTaskReply(agenttask.Reply{}, err)
			}
			state, err := store.Keep(c.Context(), optionalName(args), opts)
			return agentTaskReply(agenttask.Reply{State: state}, err)
		},
	}
	cmd.Flags().StringVar(&opts.Branch, "branch", "", "Also make this branch from the result")
	cmd.Flags().StringVar(&opts.ReviewID, "review-id", "", "Keep only the reviewed task and tree")
	return cmd
}

func agentTaskBundleCmd() *cobra.Command {
	var have []string
	cmd := &cobra.Command{
		Use:  "bundle [name]",
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			store, err := agentTaskStore(c.Context())
			if err == nil {
				err = store.Bundle(c.Context(), optionalName(args), have, os.Stdout)
			}
			if err != nil {
				_, _ = os.Stderr.WriteString(err.Error() + "\n")
				return errors.New("bundle failed")
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&have, "have", nil, "Commit the receiving repository already has")
	return cmd
}

func agentTaskDiffCmd() *cobra.Command {
	var stat bool
	cmd := &cobra.Command{
		Use:  "diff [name]",
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			store, err := agentTaskStore(c.Context())
			if err != nil {
				return err
			}
			show := store.Diff
			if stat {
				show = store.DiffStat
			}
			err = show(c.Context(), optionalName(args), os.Stdout)
			if err != nil {
				_, _ = os.Stderr.WriteString(err.Error() + "\n")
				return errors.New("diff failed")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&stat, "stat", false, "Summarise the change per file")
	return cmd
}
