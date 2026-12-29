package workspace

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/task"
	"github.com/spf13/cobra"
)

const operationPollInterval = 500 * time.Millisecond

func newTaskWaitCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "wait <task-id>",
		Short: "Wait for a background operation's result without streaming its logs",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return runTaskWait(c.Context(), globalFlags, args[0], timeout)
		},
	}
	cliflags.Add(cmd, cliflags.Duration(&timeout, names.Timeout, 0,
		"Stop waiting after this duration without canceling the operation (0 means no limit)"))
	return cmd
}

func runTaskWait(
	ctx context.Context,
	g *flags.GlobalFlags,
	id string,
	timeout time.Duration,
) error {
	if timeout < 0 {
		return fmt.Errorf("%s cannot be negative", names.Flag(names.Timeout))
	}
	emitJSON, err := resolveEmitJSON(g)
	if err != nil {
		return err
	}
	store, err := task.NewStore()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	opts := followTaskOptions{id: id, interval: operationPollInterval}
	state, err := waitForTask(ctx, store, opts, nil)
	if err != nil {
		return err
	}
	return reportTaskState(state, emitJSON)
}

func waitForTask(
	ctx context.Context,
	store taskFollowerStore,
	opts followTaskOptions,
	progress func(*task.State),
) (*task.State, error) {
	var lastReconcileError error
	ticker := time.NewTicker(opts.interval)
	defer ticker.Stop()
	for {
		state, err := readTaskForFollower(ctx, store, opts.id, &lastReconcileError)
		if err != nil {
			return nil, err
		}
		if progress != nil {
			progress(state)
		}
		if state.Status.Terminal() {
			return state, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}
