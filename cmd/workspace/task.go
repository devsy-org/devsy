package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/clierr"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/devsy-org/devsy/internal/task"
	"github.com/devsy-org/devsy/pkg/config"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/spf13/cobra"
)

// NewTaskCmd builds the workspace task parent command.
func NewTaskCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	taskCmd := &cobra.Command{
		Use:   "operation",
		Short: "Manage background operations",
	}
	taskCmd.AddCommand(newTaskListCmd(globalFlags))
	taskCmd.AddCommand(newTaskGetCmd(globalFlags))
	taskCmd.AddCommand(newTaskLogsCmd(globalFlags))
	taskCmd.AddCommand(newTaskCancelCmd(globalFlags))
	taskCmd.AddCommand(newTaskRmCmd(globalFlags))
	return taskCmd
}

type taskListCmd struct {
	*flags.GlobalFlags
	workspace string
}

func newTaskListCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &taskListCmd{GlobalFlags: globalFlags}
	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List background operations",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if c.Flags().Changed(names.Workspace) && cmd.workspace == "" {
				return fmt.Errorf("%s must not be empty", names.Flag(names.Workspace))
			}
			return cmd.run()
		},
	}
	cliflags.Add(list, cliflags.String(&cmd.workspace, names.Workspace, "",
		"Only list operations recorded for this workspace ID"))
	return list
}

func (cmd *taskListCmd) run() error {
	emitJSON, err := resolveEmitJSON(cmd.GlobalFlags)
	if err != nil {
		return err
	}

	store, err := task.NewStore()
	if err != nil {
		return err
	}
	states, err := cmd.states(store)
	if err != nil {
		return err
	}

	if emitJSON {
		out, err := json.MarshalIndent(states, "", "  ")
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(os.Stdout, string(out))
		return nil
	}

	rows := make([][]string, 0, len(states))
	for _, s := range states {
		rows = append(rows, []string{s.ID, string(s.Status), s.Command, s.WorkspaceID})
	}
	table.Print([]string{"ID", "Status", "Command", "Workspace"}, rows)
	return nil
}

func (cmd *taskListCmd) states(store *task.Store) ([]*task.State, error) {
	if cmd.workspace != "" {
		return store.ForWorkspace(cmd.workspace, "")
	}
	return store.List()
}

type taskGetCmd struct {
	*flags.GlobalFlags
}

func newTaskGetCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &taskGetCmd{GlobalFlags: globalFlags}
	return &cobra.Command{
		Use:     "status <task-id>",
		Aliases: []string{"describe", "show"},
		Short:   "Show an operation's current status",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return cmd.run(args[0])
		},
	}
}

func (cmd *taskGetCmd) run(id string) error {
	emitJSON, err := resolveEmitJSON(cmd.GlobalFlags)
	if err != nil {
		return err
	}
	store, err := task.NewStore()
	if err != nil {
		return err
	}
	state, err := store.Get(id)
	if err != nil {
		return err
	}
	return reportTaskState(state, emitJSON)
}

type taskLogsCmd struct {
	*flags.GlobalFlags

	Follow   bool
	Interval string
}

func newTaskLogsCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &taskLogsCmd{GlobalFlags: globalFlags}
	logsCmd := &cobra.Command{
		Use:     "logs <task-id>",
		Aliases: []string{"attach"},
		Short:   "Show a task's status, or follow it until it finishes",
		Args:    cobra.ExactArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.run(cobraCmd.Context(), args[0])
		},
	}
	cliflags.Add(logsCmd,
		cliflags.Bool(&cmd.Follow, names.Follow, false,
			"Poll until the task reaches a terminal state instead of reporting once").
			Shorthand("f"),
		cliflags.String(&cmd.Interval, names.Interval, "500ms",
			"Poll interval when --follow is set"),
	)
	return logsCmd
}

func (cmd *taskLogsCmd) run(ctx context.Context, id string) error {
	emitJSON, err := resolveEmitJSON(cmd.GlobalFlags)
	if err != nil {
		return err
	}
	store, err := task.NewStore()
	if err != nil {
		return err
	}

	if !cmd.Follow {
		state, err := store.Get(id)
		if err != nil {
			return err
		}
		return reportTaskState(state, emitJSON)
	}

	interval, err := time.ParseDuration(cmd.Interval)
	if err != nil {
		return fmt.Errorf("parse --interval: %w", err)
	}
	if interval <= 0 {
		return fmt.Errorf("--interval must be positive, got %q", cmd.Interval)
	}
	return followTask(ctx, store, followTaskOptions{
		id:             id,
		interval:       interval,
		emitJSON:       emitJSON,
		suppressStatus: followStatusSuppressed(cmd.NoStatus),
	})
}

func followStatusSuppressed(noStatus bool) bool {
	return noStatus && os.Getenv(config.EnvUI) != "true"
}

type followTaskOptions struct {
	id             string
	interval       time.Duration
	emitJSON       bool
	suppressStatus bool
}

type taskFollowerStore interface {
	ReconcileTask(context.Context, string) (*task.State, error)
	Get(string) (*task.State, error)
}

func followTask(ctx context.Context, store taskFollowerStore, opts followTaskOptions) error {
	var last *task.State
	var lastReconcileError error
	ticker := time.NewTicker(opts.interval)
	defer ticker.Stop()

	tailer := newFollowTailer(opts)
	defer tailer.flush(os.Stderr)

	for {
		tailer.poll(os.Stderr)

		state, err := readTaskForFollower(ctx, store, opts.id, &lastReconcileError)
		if err != nil {
			return err
		}
		if !opts.suppressStatus {
			emitTaskTransition(last, state, opts.emitJSON)
		}
		last = state

		if state.Status.Terminal() {
			// Drain completion events before the result ends the consumer's stream.
			tailer.flush(os.Stderr)
			return reportTaskState(state, opts.emitJSON)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func newFollowTailer(opts followTaskOptions) *logTailer {
	tailer := newLogTailer(opts.id)
	if opts.emitJSON && !opts.suppressStatus {
		tailer.statusOut = os.Stdout
	}
	return tailer
}

func readTaskForFollower(
	ctx context.Context,
	store taskFollowerStore,
	id string,
	lastReconcileError *error,
) (*task.State, error) {
	state, err := store.ReconcileTask(ctx, id)
	if err == nil {
		*lastReconcileError = nil
		return state, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	message := err.Error()
	if *lastReconcileError == nil || message != (*lastReconcileError).Error() {
		log.Debugf("Reconcile task %s: %s", id, message)
		*lastReconcileError = err
	}
	// Cleanup can be retried; only persisted terminal state ends the follower.
	return store.Get(id)
}

func emitTaskTransition(last, current *task.State, emitJSON bool) {
	if taskTransitionUnchanged(last, current, emitJSON) || current.Phase == "" {
		return
	}
	event := taskStatusEvent(current)
	if emitJSON {
		_ = config2.WriteStatusJSON(os.Stdout, event)
		return
	}
	_, _ = fmt.Fprintf(os.Stdout, "task %s: %s\n", current.ID, current.Phase)
}

func taskTransitionUnchanged(last, current *task.State, emitJSON bool) bool {
	if last == nil {
		return false
	}
	same := last.Phase == current.Phase && last.Step == current.Step &&
		last.Status == current.Status && last.OperationID == current.OperationID
	return same && (!emitJSON || last.DurationMs == current.DurationMs)
}

func taskStatusEvent(current *task.State) status.Event {
	event := status.Event{
		Phase:             status.Phase(current.Phase),
		Step:              current.Step,
		OperationID:       current.OperationID,
		ParentOperationID: current.ParentOperationID,
		Duration:          time.Duration(current.DurationMs) * time.Millisecond,
		State:             status.StateStarted,
	}
	switch current.Status {
	case task.StatusSucceeded:
		event.State = status.StateSucceeded
	case task.StatusFailed:
		event.State = status.StateFailed
		event.Error = &status.ErrorInfo{
			Code:    current.ErrorCode,
			Message: taskErrorMessage(current),
			Hint:    current.ErrorHint,
			Context: current.ErrorContext,
		}
	}
	return event
}

type taskCancelCmd struct {
	*flags.GlobalFlags
}

func newTaskCancelCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &taskCancelCmd{GlobalFlags: globalFlags}
	return &cobra.Command{
		Use:     "cancel <task-id>",
		Aliases: []string{"stop"},
		Short:   "Stop a task's process and mark it failed",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return cmd.run(args[0])
		},
	}
}

func (cmd *taskCancelCmd) run(id string) error {
	emitJSON, err := resolveEmitJSON(cmd.GlobalFlags)
	if err != nil {
		return err
	}
	store, err := task.NewStore()
	if err != nil {
		return err
	}
	if err := store.Open(id).Cancel(); err != nil {
		return err
	}
	state, err := store.Get(id)
	if err != nil {
		return err
	}

	// Report the raw state. Canceling is not itself a failure.
	if emitJSON {
		return json.NewEncoder(os.Stdout).Encode(state)
	}
	_, _ = fmt.Fprintf(os.Stdout, "task %s: canceled\n", state.ID)
	return nil
}

type taskRmCmd struct {
	*flags.GlobalFlags

	Force bool
}

func newTaskRmCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &taskRmCmd{GlobalFlags: globalFlags}
	rmCmd := &cobra.Command{
		Use:     "delete <task-id>",
		Aliases: []string{"rm", "remove"},
		Short:   "Delete a finished operation's state",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return cmd.run(args[0])
		},
	}
	cliflags.Add(rmCmd,
		cliflags.Bool(&cmd.Force, names.Force, false,
			"Stop the task first if it's still pending or running, then delete"),
	)
	return rmCmd
}

func (cmd *taskRmCmd) run(id string) error {
	emitJSON, err := resolveEmitJSON(cmd.GlobalFlags)
	if err != nil {
		return err
	}
	store, err := task.NewStore()
	if err != nil {
		return err
	}
	if cmd.Force {
		if err := store.Open(id).Cancel(); err != nil {
			return err
		}
	}
	if err := store.Delete(id, cmd.Force); err != nil {
		return err
	}

	if emitJSON {
		return json.NewEncoder(os.Stdout).Encode(struct{}{})
	}
	_, _ = fmt.Fprintf(os.Stdout, "task %s: removed\n", id)
	return nil
}

func resolveEmitJSON(g *flags.GlobalFlags) (bool, error) {
	mode, err := output.ResolveMode(g.ResultFormat)
	if err != nil {
		return false, err
	}
	return mode == output.ModeJSON, nil
}

func reportTaskState(state *task.State, emitJSON bool) error {
	// Let the command root own final error rendering. Writing an error envelope
	// here and then returning an error would emit the same failure twice in
	// machine mode (and print it twice for human consumers).
	if state.Status == task.StatusFailed {
		return taskStateError(state)
	}
	if emitJSON {
		return reportTaskStateJSON(state)
	}

	_, _ = fmt.Fprintf(os.Stdout, "task %s: %s\n", state.ID, state.Status)
	return nil
}

// taskErrorMessage falls back to a generic message when a failed task has
// no recorded error, so callers never see a blank error.
func taskErrorMessage(state *task.State) string {
	if state.Error != "" {
		return state.Error
	}
	return fmt.Sprintf("task %s failed", state.ID)
}

func reportTaskStateJSON(state *task.State) error {
	switch state.Status {
	case task.StatusFailed:
		return taskStateError(state)
	case task.StatusSucceeded:
		return config2.WriteResultJSON(os.Stdout, resultEnvelopeFrom(state))
	default:
		if state.Phase == "" {
			return fmt.Errorf("task %s has no current status phase", state.ID)
		}
		return config2.WriteStatusJSON(os.Stdout, taskStatusEvent(state))
	}
}

func taskStateError(state *task.State) error {
	code := clierr.Code(state.ErrorCode)
	if code == "" {
		code = clierr.CodeUnknown
	}
	return &clierr.CLIError{
		Code:    code,
		Message: taskErrorMessage(state),
		Hint:    state.ErrorHint,
		Context: state.ErrorContext,
	}
}

func resultEnvelopeFrom(state *task.State) config2.ResultEnvelope {
	if state.Result == nil {
		return config2.ResultEnvelope{RunID: state.RunID}
	}
	var workspaceFolder string
	if state.Result.SubstitutionContext != nil {
		workspaceFolder = state.Result.SubstitutionContext.ContainerWorkspaceFolder
	}
	return config2.ResultEnvelope{
		ContainerID:           config2.GetContainerID(state.Result),
		RemoteUser:            config2.GetRemoteUser(state.Result),
		RemoteWorkspaceFolder: workspaceFolder,
		Warnings:              state.Result.HostWarnings,
		Recovery:              state.Result.RecoveryContainer,
		RunID:                 state.RunID,
	}
}
