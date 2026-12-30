package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/devcontainer"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/workspacemove"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

const (
	moveJournalFile = "move.json"
	moveHelperImage = "debian:bookworm-slim"
	composeLabel    = "com.docker.compose.project"
)

type MoveCmd struct {
	*flags.GlobalFlags

	To            string
	Machine       string
	Undo          bool
	Resume        bool
	Finish        bool
	Status        bool
	StopRunning   bool
	DiscardCopy   bool
	ReplaceFolder bool
}

func NewMoveCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &MoveCmd{GlobalFlags: globalFlags}
	moveCmd := &cobra.Command{
		Use:   "move <workspace> --to <provider>",
		Short: "Move a workspace to another machine (experimental)",
		Long: "Move a workspace's container, volumes and project files to another provider's machine.\n" +
			"The workspace is stopped, copied, checked and started there. The original stays, stopped,\n" +
			"until --finish; --undo brings it back. Running processes are not moved.",
		Args: cobra.ExactArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context(), args[0])
		},
		ValidArgsFunction: func(
			rootCmd *cobra.Command, args []string, toComplete string,
		) ([]string, cobra.ShellCompDirective) {
			return completion.GetWorkspaceSuggestions(rootCmd, completion.SuggestionRequest{
				Context:    cmd.Context,
				Provider:   cmd.Provider,
				Args:       args,
				ToComplete: toComplete,
				Owner:      cmd.Owner,
			})
		},
	}
	cmd.addFlags(moveCmd)
	moveCmd.MarkFlagsMutuallyExclusive("undo", "finish")
	moveCmd.MarkFlagsMutuallyExclusive("undo", "resume")
	return moveCmd
}

type moveJob struct {
	cmd       *MoveCmd
	config    *config.Config
	workspace *provider.Workspace
	dir       string
	journal   string
}

func (cmd *MoveCmd) Run(ctx context.Context, name string) error {
	job, err := cmd.job(name)
	if err != nil {
		return err
	}
	if cmd.Status {
		return job.status()
	}
	unlock, err := job.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if !cmd.Finish {
		if err := job.refuseLimited(ctx); err != nil {
			return err
		}
	}
	switch {
	case cmd.Undo:
		return job.undo(ctx)
	case cmd.Finish:
		return job.finish(ctx)
	case cmd.Resume:
		return job.resume(ctx)
	}
	return job.start(ctx)
}

func (j *moveJob) refuseLimited(ctx context.Context) error {
	state, err := netlimit.Load(j.workspace.Context, j.workspace.ID)
	if err != nil {
		return err
	}
	if state == nil {
		project, err := j.attachedComposeLimit(ctx)
		if err != nil || project == "" {
			return err
		}
	}
	return fmt.Errorf("a move would drop the limit of %s; remove it first with "+
		"'devsy workspace limit %s --off'", j.workspace.ID, j.workspace.ID)
}

func (j *moveJob) attachedComposeLimit(ctx context.Context) (string, error) {
	if j.workspace.Machine.ID != "" {
		return "", nil
	}
	source, err := j.endpoint(moveSide{Provider: j.workspace.Provider})
	if err != nil {
		return "", err
	}
	return workspace2.DetectComposeLimit(ctx, source.client)
}

func (cmd *MoveCmd) job(name string) (*moveJob, error) {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return nil, err
	}
	ws, err := provider.LoadWorkspaceConfig(devsyConfig.DefaultContext, name)
	if err != nil || ws == nil {
		return nil, fmt.Errorf("workspace %s not found", name)
	}
	dir, err := provider.GetWorkspaceDir(ws.Context, ws.ID)
	if err != nil {
		return nil, err
	}
	return &moveJob{
		cmd: cmd, config: devsyConfig, workspace: ws, dir: dir,
		journal: filepath.Join(dir, moveJournalFile),
	}, nil
}

func (cmd *MoveCmd) addFlags(moveCmd *cobra.Command) {
	cliflags.Add(
		moveCmd,
		cliflags.String(&cmd.To, "to", "", "Provider the workspace moves to"),
		cliflags.String(&cmd.Machine, "machine", "",
			"Existing machine to move to, instead of creating one with the --to provider"),
		cliflags.Bool(&cmd.Undo, "undo", false, "Remove the copy and start the original again"),
		cliflags.Bool(&cmd.Resume, "resume", false, "Continue a move that was interrupted"),
		cliflags.Bool(&cmd.Finish, "finish", false, "Delete the original after a completed move"),
		cliflags.Bool(&cmd.Status, "status", false, "Show the state of the workspace's move"),
		cliflags.Bool(
			&cmd.StopRunning,
			"stop-running",
			false,
			"Move even though programs are running in the workspace; they are stopped and not moved",
		),
		cliflags.Bool(&cmd.DiscardCopy, "discard-copy", false,
			"With --undo after a completed move, discard what was done on the copy"),
		cliflags.Bool(&cmd.ReplaceFolder, "replace-folder", false,
			"Set aside a project folder that already has files on the target, instead of refusing"),
	)
}

func (job *moveJob) checkRequest() error {
	ws := job.workspace
	if job.cmd.To == "" && job.cmd.Machine == "" {
		return fmt.Errorf("say where to move %s with --to <provider>", ws.ID)
	}
	if _, err := os.Stat(job.journal); err == nil {
		return fmt.Errorf(
			"%s already has a move; use --status, then --resume, --undo or --finish", ws.ID,
		)
	}
	return nil
}

func (job *moveJob) start(ctx context.Context) (err error) {
	if err := job.checkRequest(); err != nil {
		return err
	}
	source, err := job.endpoint(job.current())
	if err != nil {
		return err
	}
	if err := source.connect(ctx); err != nil {
		return err
	}
	target, err := job.destination(ctx)
	if err != nil {
		return err
	}
	moving := false
	defer func() {
		if !moving {
			err = errors.Join(err, job.deleteCreated(ctx, target.created))
		}
	}()
	if err := target.connect(ctx); err != nil {
		return err
	}
	journal, err := job.prepare(ctx, source, target)
	if err != nil {
		return err
	}
	moving = true
	return job.run(ctx, journal)
}

func (job *moveJob) prepare(
	ctx context.Context,
	source, target *moveEndpoint,
) (*workspacemove.Journal, error) {
	journal, compose, err := job.plan(ctx, source, target)
	if err != nil {
		return nil, err
	}
	if err := job.refuseUnsafe(journal); err != nil {
		return nil, err
	}
	record := &moveRecord{
		Before: source.side, After: target.side,
		CreatedMachine: target.created, Compose: compose,
	}
	return journal, record.save(job.dir)
}

func sameInvocation(a, b workspacemove.Host) bool {
	return !a.Remote && !b.Remote && a.DockerHost == b.DockerHost &&
		slices.Equal(a.Docker, b.Docker) &&
		slices.Equal(a.Env, b.Env)
}

func (job *moveJob) plan(
	ctx context.Context,
	source, target *moveEndpoint,
) (*workspacemove.Journal, *composeMove, error) {
	ws := job.workspace
	if sameInvocation(source.host, target.host) {
		return nil, nil, fmt.Errorf("providers %s and %s use the same Docker host",
			source.host.Name, target.host.Name)
	}
	opts := workspacemove.PlanOptions{
		ID:          fmt.Sprintf("%s-%x", ws.ID, time.Now().Unix()),
		Selector:    config.DevcontainerIDLabel + "=" + devcontainer.GetRunnerIDFromWorkspace(ws),
		Source:      source.host,
		Target:      target.host,
		HelperImage: moveHelperImage,
		JournalPath: job.journal,
		SetAside:    job.cmd.ReplaceFolder,
		PathMap:     pathMap(source.content, target.content),
	}
	journal, err := workspacemove.BuildPlan(ctx, opts)
	if errors.Is(err, workspacemove.ErrNoContainers) {
		return nil, nil, fmt.Errorf(
			"%w; start the workspace once with `devsy workspace up %s` before moving it",
			err,
			ws.ID,
		)
	}
	if err != nil {
		return nil, nil, err
	}
	sides := &composeSides{source: source, target: target, journal: journal}
	return job.planCompose(ctx, opts, sides)
}

func pathMap(from, to string) map[string]string {
	if from == to {
		return nil
	}
	return map[string]string{from: to}
}

func (job *moveJob) planCompose(
	ctx context.Context,
	opts workspacemove.PlanOptions,
	sides *composeSides,
) (*workspacemove.Journal, *composeMove, error) {
	project := composeProject(sides.journal)
	if project == "" {
		return sides.journal, nil, nil
	}
	opts.Selector = composeLabel + "=" + project
	opts.KeepImages = true
	remote := opts.Source.Remote || opts.Target.Remote
	if remote {
		opts.Relocate = true
		opts.Extra = []workspacemove.BindPlan{
			{Source: sides.source.content, Target: sides.target.content},
		}
	}
	journal, err := workspacemove.BuildPlan(ctx, opts)
	if err != nil || !remote {
		return journal, nil, err
	}
	sides.journal = journal
	compose, err := job.relocateCompose(ctx, sides)
	return journal, compose, err
}

func composeProject(journal *workspacemove.Journal) string {
	for _, c := range journal.Containers {
		if project := c.Labels[composeLabel]; project != "" {
			return project
		}
	}
	return ""
}

func (job *moveJob) refuseUnsafe(journal *workspacemove.Journal) error {
	if job.cmd.StopRunning {
		return nil
	}
	return refusal(job.workspace.ID, workspaceProcesses(journal))
}

func (job *moveJob) run(ctx context.Context, journal *workspacemove.Journal) error {
	switch journal.State {
	case workspacemove.StateMoved:
		return job.switchProvider(journal)
	case workspacemove.StateUndoing:
		return fmt.Errorf(
			"the move is being undone; run `devsy workspace move %s --undo` again",
			job.workspace.ID,
		)
	}
	engine, err := job.engine(journal)
	if err != nil {
		return err
	}
	if err := engine.Run(ctx); err != nil {
		if journal.State != workspacemove.StateAborted {
			return err
		}
		record, loadErr := loadMoveRecord(job.dir)
		if loadErr != nil {
			return errors.Join(err, loadErr)
		}
		job.archive("aborted")
		return errors.Join(err, job.deleteCreated(ctx, record.CreatedMachine))
	}
	return job.switchProvider(journal)
}

func (job *moveJob) switchProvider(journal *workspacemove.Journal) error {
	record, err := loadMoveRecord(job.dir)
	if err != nil {
		return err
	}
	ws := job.workspace
	if err := job.apply(record.After); err != nil {
		return fmt.Errorf("the copy runs on %s but the workspace record could not be updated: %w",
			journal.Target.Name, err)
	}
	report(
		"%s now runs on %s. The original is kept, stopped. Run `devsy workspace move %s --finish` "+
			"to delete it or `--undo --discard-copy` to go back.",
		ws.ID,
		journal.Target.Name,
		ws.ID,
	)
	printStopped(journal)
	return nil
}

func report(format string, args ...any) {
	_, _ = fmt.Fprintf(os.Stdout, format+"\n", args...)
}

func (job *moveJob) engine(journal *workspacemove.Journal) (*workspacemove.Engine, error) {
	engine := &workspacemove.Engine{Journal: journal, Logf: log.Infof}
	if !journal.Relocate {
		return engine, nil
	}
	record, err := loadMoveRecord(job.dir)
	if err != nil {
		return nil, err
	}
	if record.Compose == nil {
		return nil, fmt.Errorf("the record of the move has nothing about its Compose files")
	}
	engine.Relocation = record.Compose
	return engine, nil
}

func printStopped(journal *workspacemove.Journal) {
	for _, process := range userProcesses(workspaceProcesses(journal)) {
		report("was running and was not moved: %s", process)
	}
	for _, note := range journal.NotMoved {
		report("not moved: %s", note)
	}
}

func workspaceProcesses(journal *workspacemove.Journal) []string {
	var processes []string
	for _, c := range journal.Containers {
		if _, workspace := c.Labels[config.DevcontainerIDLabel]; workspace {
			processes = append(processes, c.Processes...)
		}
	}
	return processes
}

func (job *moveJob) load() (*workspacemove.Journal, error) {
	journal, err := workspacemove.LoadJournal(job.journal)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s has no move in progress", job.workspace.ID)
	}
	return journal, err
}

func (job *moveJob) reopen(ctx context.Context) (*workspacemove.Journal, *moveRecord, error) {
	journal, err := job.load()
	if err != nil {
		return nil, nil, err
	}
	record, err := loadMoveRecord(job.dir)
	if err != nil {
		return nil, nil, err
	}
	if err := job.reattach(ctx, record.Before, &journal.Source); err != nil {
		return nil, nil, err
	}
	if err := job.reattach(ctx, record.After, &journal.Target); err != nil {
		return nil, nil, err
	}
	return journal, record, nil
}

func (job *moveJob) reattach(ctx context.Context, side moveSide, host *workspacemove.Host) error {
	end, err := job.endpoint(side)
	if err != nil {
		return err
	}
	if err := end.start(ctx); err != nil {
		log.Warnf("could not start the machine of %s: %v", host.Name, err)
	}
	host.Exec, host.Dial = end.host.Exec, end.host.Dial
	return nil
}

func (job *moveJob) resume(ctx context.Context) error {
	journal, _, err := job.reopen(ctx)
	if err != nil {
		return err
	}
	return job.run(ctx, journal)
}

func (job *moveJob) undo(ctx context.Context) error {
	journal, record, err := job.reopen(ctx)
	if err != nil {
		return err
	}
	if journal.State == workspacemove.StateMoved && !job.cmd.DiscardCopy {
		return fmt.Errorf(
			"undo deletes the copy on %s and anything done there since the move; "+
				"pass --discard-copy as well to do that", journal.Target.Name,
		)
	}
	engine, err := job.engine(journal)
	if err != nil {
		return err
	}
	if err := engine.Abort(ctx); err != nil {
		return err
	}
	if err := job.apply(record.Before); err != nil {
		return fmt.Errorf(
			"the original runs again, but the workspace record was not restored: %w",
			err,
		)
	}
	job.archive("undone")
	report("%s runs on %s again; the copy on %s is removed",
		job.workspace.ID, journal.Source.Name, journal.Target.Name)
	return job.deleteCreated(ctx, record.CreatedMachine)
}

func (job *moveJob) finish(ctx context.Context) error {
	journal, record, err := job.reopen(ctx)
	if err != nil {
		return err
	}
	engine, err := job.engine(journal)
	if err != nil {
		return err
	}
	if journal.State == workspacemove.StateMoved {
		if err := job.apply(record.After); err != nil {
			return fmt.Errorf(
				"the workspace record could not be updated, so the original is kept: %w", err,
			)
		}
	}
	if err := engine.Finish(ctx); err != nil {
		return err
	}
	job.archive("finished")
	report("the original of %s on %s is deleted; its project folder was left in place",
		job.workspace.ID, journal.Source.Name)
	if old := record.Before.Machine; old.ID != "" && old.ID != record.After.Machine.ID {
		report("machine %s still exists; if nothing else needs it: devsy machine delete %s",
			old.ID, old.ID)
	}
	return nil
}

func (job *moveJob) archive(suffix string) {
	_ = os.Rename(job.journal, filepath.Join(job.dir, "move-"+suffix+".json"))
	_ = os.Remove(filepath.Join(job.dir, moveRecordFile))
	_ = os.Remove(job.journal + ".lock")
}

func (job *moveJob) status() error {
	journal, err := job.load()
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(os.Stdout, "%s: %s, from %s to %s\n",
		job.workspace.ID, journal.State, journal.Source.Name, journal.Target.Name)
	for _, step := range journal.Steps {
		mark := "todo"
		if step.Done {
			mark = "done"
		}
		_, _ = fmt.Fprintf(os.Stdout, "  %s  %s\n", mark, step.Name)
	}
	if journal.LastError != "" {
		_, _ = fmt.Fprintf(os.Stdout, "  last error: %s\n", journal.LastError)
	}
	return nil
}
