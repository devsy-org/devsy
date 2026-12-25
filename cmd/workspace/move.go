package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/workspacemove"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer"
	cliflags "github.com/devsy-org/devsy/pkg/flags"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/spf13/cobra"
)

const (
	moveJournalFile  = "move.json"
	moveProviderFile = "move-provider-before.json"
	moveHelperImage  = "debian:bookworm-slim"
	dockerHostOption = "DOCKER_HOST"
	composeLabel     = "com.docker.compose.project"
)

type MoveCmd struct {
	*flags.GlobalFlags

	To          string
	Undo        bool
	Resume      bool
	Finish      bool
	Status      bool
	StopRunning bool
}

func NewMoveCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &MoveCmd{GlobalFlags: globalFlags}
	moveCmd := &cobra.Command{
		Use:   "move <workspace> --to <provider>",
		Short: "Move a workspace to another machine (experimental)",
		Long: "Move a workspace's container, volumes and project files to the Docker host of another provider.\n" +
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
	cliflags.Add(
		moveCmd,
		cliflags.String(&cmd.To, "to", "", "Provider whose Docker host the workspace moves to"),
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
	)
	return moveCmd
}

type moveTarget struct {
	workspace *provider.Workspace
	dir       string
	journal   string
}

func (cmd *MoveCmd) Run(ctx context.Context, name string) error {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}
	ws, err := provider.LoadWorkspaceConfig(devsyConfig.DefaultContext, name)
	if err != nil || ws == nil {
		return fmt.Errorf("workspace %s not found", name)
	}
	dir, err := provider.GetWorkspaceDir(ws.Context, ws.ID)
	if err != nil {
		return err
	}
	target := &moveTarget{workspace: ws, dir: dir, journal: filepath.Join(dir, moveJournalFile)}
	return cmd.dispatch(ctx, devsyConfig, target)
}

func (cmd *MoveCmd) dispatch(
	ctx context.Context,
	devsyConfig *config.Config,
	target *moveTarget,
) error {
	switch {
	case cmd.Status:
		return cmd.status(target)
	case cmd.Undo:
		return cmd.undo(ctx, target)
	case cmd.Finish:
		return cmd.finish(ctx, target)
	case cmd.Resume:
		return cmd.resume(ctx, devsyConfig, target)
	}
	return cmd.start(ctx, devsyConfig, target)
}

func (cmd *MoveCmd) engine(journal *workspacemove.Journal) *workspacemove.Engine {
	return &workspacemove.Engine{Journal: journal, Logf: log.Infof}
}

type moveEnds struct {
	source  workspacemove.Host
	target  workspacemove.Host
	to      string
	options map[string]config.OptionValue
}

func (cmd *MoveCmd) checkRequest(target *moveTarget) error {
	ws := target.workspace
	if cmd.To == "" {
		return fmt.Errorf("say where to move %s with --to <provider>", ws.ID)
	}
	if _, err := os.Stat(target.journal); err == nil {
		return fmt.Errorf(
			"%s already has a move; use --status, then --resume, --undo or --finish", ws.ID,
		)
	}
	if ws.Machine.ID != "" {
		return fmt.Errorf(
			"%s runs on machine %s; only workspaces on a Docker host can move for now",
			ws.ID, ws.Machine.ID,
		)
	}
	if cmd.To == ws.Provider.Name {
		return fmt.Errorf("%s is already on provider %s", ws.ID, cmd.To)
	}
	return nil
}

func (cmd *MoveCmd) ends(devsyConfig *config.Config, ws *provider.Workspace) (*moveEnds, error) {
	source, err := dockerHostOf(devsyConfig, ws.Context, ws.Provider.Name, ws.Provider.Options)
	if err != nil {
		return nil, err
	}
	options := devsyConfig.Current().ProviderOptions(cmd.To)
	target, err := dockerHostOf(devsyConfig, ws.Context, cmd.To, options)
	if err != nil {
		return nil, err
	}
	if source.DockerHost == target.DockerHost {
		return nil, fmt.Errorf(
			"providers %s and %s use the same Docker host", ws.Provider.Name, cmd.To,
		)
	}
	return &moveEnds{source: source, target: target, to: cmd.To, options: options}, nil
}

func (cmd *MoveCmd) start(
	ctx context.Context,
	devsyConfig *config.Config,
	target *moveTarget,
) error {
	ws := target.workspace
	if err := cmd.checkRequest(target); err != nil {
		return err
	}
	ends, err := cmd.ends(devsyConfig, ws)
	if err != nil {
		return err
	}
	journal, err := cmd.plan(ctx, target, ends)
	if err != nil {
		return err
	}
	if err := cmd.refuseUnsafe(journal); err != nil {
		return err
	}
	before, err := json.Marshal(ws.Provider)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(target.dir, moveProviderFile), before, 0o600); err != nil {
		return err
	}
	return cmd.run(ctx, target, journal, ends)
}

func dockerHostOf(
	devsyConfig *config.Config, contextName, name string, options map[string]config.OptionValue,
) (workspacemove.Host, error) {
	added := devsyConfig.Current().Providers[name]
	if added == nil {
		return workspacemove.Host{}, fmt.Errorf(
			"provider %s is not set up; add it with `devsy provider add`",
			name,
		)
	}
	if !added.Initialized {
		return workspacemove.Host{}, fmt.Errorf(
			"provider %s was added but never set up; run `devsy provider use %s` once, "+
				"or `devsy provider init %s`",
			name, name, name,
		)
	}
	providerConfig, err := provider.LoadProviderConfig(contextName, name)
	if err != nil {
		return workspacemove.Host{}, fmt.Errorf("load provider %s: %w", name, err)
	}
	_, hasDockerHost := providerConfig.Options[dockerHostOption]
	if !hasDockerHost || providerConfig.IsMachineProvider() || providerConfig.IsProxyProvider() {
		return workspacemove.Host{}, fmt.Errorf(
			"provider %s is not a Docker provider; a move works only between Docker providers for now "+
				"(add one for the other machine with `devsy provider add docker --name <name> -o DOCKER_HOST=ssh://user@host`)",
			name,
		)
	}
	return workspacemove.Host{Name: name, DockerHost: options[dockerHostOption].Value}, nil
}

func (cmd *MoveCmd) plan(
	ctx context.Context,
	target *moveTarget,
	ends *moveEnds,
) (*workspacemove.Journal, error) {
	ws := target.workspace
	opts := workspacemove.PlanOptions{
		ID:          fmt.Sprintf("%s-%x", ws.ID, time.Now().Unix()),
		Selector:    config.DevcontainerIDLabel + "=" + devcontainer.GetRunnerIDFromWorkspace(ws),
		Source:      ends.source,
		Target:      ends.target,
		HelperImage: moveHelperImage,
		JournalPath: target.journal,
	}
	journal, err := workspacemove.BuildPlan(ctx, opts)
	if errors.Is(err, workspacemove.ErrNoContainers) {
		return nil, fmt.Errorf(
			"%w; start the workspace once with `devsy workspace up %s` before moving it",
			err,
			ws.ID,
		)
	}
	if err != nil {
		return nil, err
	}
	project := composeProject(journal)
	if project == "" {
		return journal, nil
	}
	if strings.HasPrefix(ends.source.DockerHost, "ssh://") ||
		strings.HasPrefix(ends.target.DockerHost, "ssh://") {
		return nil, fmt.Errorf(
			"this is a Docker Compose workspace; it cannot move over an ssh:// Docker host for now",
		)
	}
	opts.Selector = composeLabel + "=" + project
	opts.KeepImages = true
	return workspacemove.BuildPlan(ctx, opts)
}

func composeProject(journal *workspacemove.Journal) string {
	for _, c := range journal.Containers {
		if project := c.Labels[composeLabel]; project != "" {
			return project
		}
	}
	return ""
}

func (cmd *MoveCmd) refuseUnsafe(journal *workspacemove.Journal) error {
	var running []string
	for _, c := range journal.Containers {
		if _, workspace := c.Labels[config.DevcontainerIDLabel]; !workspace {
			continue
		}
		running = append(running, userProcesses(c.Processes)...)
	}
	if len(running) > 0 && !cmd.StopRunning {
		return fmt.Errorf(
			"programs are running in the workspace and would be stopped, not moved:\n  %s\n"+
				"if an agent is working there, let it finish first; to move anyway pass --stop-running",
			strings.Join(running, "\n  "),
		)
	}
	return nil
}

func userProcesses(processes []string) []string {
	var user []string
	for i, process := range processes {
		fields := strings.Fields(process)
		if i == 0 || len(fields) < 2 {
			continue
		}
		command := strings.Join(fields[1:], " ")
		if strings.Contains(command, "devsy") || strings.HasPrefix(command, "/sbin/docker-init") ||
			strings.HasPrefix(
				command,
				"sleep ",
			) || strings.HasPrefix(command, "/bin/sh -c echo Container started") {
			continue
		}
		user = append(user, command)
	}
	return user
}

func (cmd *MoveCmd) run(
	ctx context.Context,
	target *moveTarget,
	journal *workspacemove.Journal,
	ends *moveEnds,
) error {
	to, options := ends.to, ends.options
	if err := cmd.engine(journal).Run(ctx); err != nil {
		if journal.State == workspacemove.StateAborted {
			cmd.archive(target, "aborted")
		}
		return err
	}
	ws := target.workspace
	ws.Provider = provider.WorkspaceProviderConfig{Name: to, Options: options}
	if err := provider.SaveWorkspaceConfig(ws); err != nil {
		return fmt.Errorf(
			"the copy runs on %s but the workspace record could not be updated: %w",
			to,
			err,
		)
	}
	log.Infof(
		"%s now runs on %s. The original is kept, stopped. Run `devsy workspace move %s --finish` to delete it "+
			"or `--undo` to go back.",
		ws.ID,
		to,
		ws.ID,
	)
	printStopped(journal)
	return nil
}

func printStopped(journal *workspacemove.Journal) {
	for _, c := range journal.Containers {
		for _, process := range userProcesses(c.Processes) {
			log.Infof("was running and was not moved: %s", process)
		}
	}
	for _, note := range journal.NotMoved {
		log.Infof("not moved: %s", note)
	}
}

func (cmd *MoveCmd) load(target *moveTarget) (*workspacemove.Journal, error) {
	journal, err := workspacemove.LoadJournal(target.journal)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s has no move in progress", target.workspace.ID)
	}
	return journal, err
}

func (cmd *MoveCmd) resume(
	ctx context.Context,
	devsyConfig *config.Config,
	target *moveTarget,
) error {
	journal, err := cmd.load(target)
	if err != nil {
		return err
	}
	to := journal.Target.Name
	ends := &moveEnds{to: to, options: devsyConfig.Current().ProviderOptions(to)}
	return cmd.run(ctx, target, journal, ends)
}

func (cmd *MoveCmd) undo(ctx context.Context, target *moveTarget) error {
	journal, err := cmd.load(target)
	if err != nil {
		return err
	}
	if err := cmd.engine(journal).Abort(ctx); err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(target.dir, moveProviderFile))
	if err != nil {
		return fmt.Errorf("the original runs again, but its provider record is missing: %w", err)
	}
	ws := target.workspace
	before := provider.WorkspaceProviderConfig{}
	if err := json.Unmarshal(raw, &before); err != nil {
		return err
	}
	ws.Provider = before
	if err := provider.SaveWorkspaceConfig(ws); err != nil {
		return err
	}
	cmd.archive(target, "undone")
	log.Infof(
		"%s runs on %s again; the copy on %s is removed",
		ws.ID,
		ws.Provider.Name,
		journal.Target.Name,
	)
	return nil
}

func (cmd *MoveCmd) finish(ctx context.Context, target *moveTarget) error {
	journal, err := cmd.load(target)
	if err != nil {
		return err
	}
	if err := cmd.engine(journal).Finish(ctx); err != nil {
		return err
	}
	cmd.archive(target, "finished")
	log.Infof(
		"the original of %s on %s is deleted; its project folder was left in place",
		target.workspace.ID, journal.Source.Name,
	)
	return nil
}

func (cmd *MoveCmd) archive(target *moveTarget, suffix string) {
	_ = os.Rename(target.journal, filepath.Join(target.dir, "move-"+suffix+".json"))
	_ = os.Remove(filepath.Join(target.dir, moveProviderFile))
	_ = os.Remove(target.journal + ".lock")
}

func (cmd *MoveCmd) status(target *moveTarget) error {
	journal, err := cmd.load(target)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(os.Stdout, "%s: %s, from %s to %s\n",
		target.workspace.ID, journal.State, journal.Source.Name, journal.Target.Name)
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
