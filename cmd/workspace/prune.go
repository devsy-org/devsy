package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agentprobe"
	"github.com/devsy-org/devsy/internal/branchworktree"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/table"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

const (
	pruneStopped = "stopped"
	pruneDeleted = "deleted"
	pruneSkipped = "skipped"
	pruneFailed  = "failed"
)

const pruneTimeout = 15 * time.Minute

var errExpiryChanged = status.NewSkip("the expiry changed, so the workspace was kept")

type PruneResult struct {
	Workspace string    `json:"workspace"`
	ExpiresAt time.Time `json:"expiresAt"`
	OnExpiry  string    `json:"onExpiry"`
	Result    string    `json:"result"`
	Detail    string    `json:"detail,omitempty"`
}

type PruneOptions struct {
	DryRun     bool
	StopOnly   bool
	Workspaces []string
}

type PruneCmd struct {
	*flags.GlobalFlags
	PruneOptions
	Expired        bool
	Merged         bool
	IncludeIgnored bool
}

func NewPruneCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &PruneCmd{GlobalFlags: globalFlags}
	pruneCmd := &cobra.Command{
		Use:   "prune (--expired | --merged) [workspace...]",
		Short: "Clean up expired workspaces or merged branches",
		Long: "With --expired, stop workspaces whose expiry time has passed. A workspace " +
			"created with --on-expiry delete is deleted instead, including any work that was " +
			"not pushed.\n\nWith --merged, delete the workspaces made by up --branch whose " +
			"branch is merged into the default branch, along with their worktree folders. " +
			"Anything with uncommitted or unmerged work, or an unclear state, is kept.",
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			cmd.Workspaces = args
			return cmd.run(cobraCmd.Context(), os.Stdout)
		},
	}
	cliflags.Add(
		pruneCmd,
		cliflags.Bool(&cmd.Expired, names.Expired, false, "Act on expired workspaces"),
		cliflags.Bool(&cmd.DryRun, names.DryRun, false,
			"Show what would happen without changing anything"),
		cliflags.Bool(&cmd.StopOnly, names.StopOnly, false,
			"Stop workspaces set to be deleted instead of deleting them"),
		cliflags.Bool(&cmd.Merged, names.Merged, false,
			"Delete workspaces and worktrees of merged branches"),
		cliflags.Bool(&cmd.IncludeIgnored, names.IncludeIgnored, false,
			"With --merged, also delete worktree folders that hold ignored files"),
	)
	pruneCmd.MarkFlagsOneRequired(names.Expired, names.Merged)
	pruneCmd.MarkFlagsMutuallyExclusive(names.Expired, names.Merged)
	pruneCmd.MarkFlagsMutuallyExclusive(names.Merged, names.StopOnly)
	return pruneCmd
}

func (cmd *PruneCmd) run(ctx context.Context, out io.Writer) error {
	if !cmd.Expired && !cmd.Merged {
		return errors.New("pass --expired or --merged to choose what to clean up")
	}
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	if cmd.Merged {
		return cmd.runMerged(ctx, out, mode)
	}
	results, pruneErr := PruneExpired(ctx, cmd.GlobalFlags, cmd.PruneOptions)
	if mode == output.ModeJSON {
		if err := json.NewEncoder(out).Encode(results); err != nil {
			return err
		}
		return pruneErr
	}
	rows := make([][]string, 0, len(results))
	for _, result := range results {
		rows = append(rows, []string{
			result.Workspace,
			result.ExpiresAt.Format(time.RFC3339),
			result.OnExpiry,
			result.Result,
			result.Detail,
		})
	}
	table.Print([]string{"Name", "Expired", "On Expiry", "Result", "Detail"}, rows)
	return pruneErr
}

func (cmd *PruneCmd) runMerged(ctx context.Context, out io.Writer, mode string) error {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}
	results, pruneErr := branchworktree.Clean(ctx, branchworktree.CleanOptions{
		DevsyConfig:    devsyConfig,
		Owner:          cmd.Owner,
		Workspaces:     cmd.Workspaces,
		DryRun:         cmd.DryRun,
		IncludeIgnored: cmd.IncludeIgnored,
	})
	if mode == output.ModeJSON {
		if err := json.NewEncoder(out).Encode(results); err != nil {
			return err
		}
		return pruneErr
	}
	rows := make([][]string, 0, len(results))
	for _, result := range results {
		rows = append(rows, []string{result.Workspace, result.Branch, result.Result, result.Detail})
	}
	table.Print([]string{"Name", "Branch", "Result", "Detail"}, rows)
	if err := printRemoveCommands(out, results); err != nil {
		return err
	}
	return pruneErr
}

func printRemoveCommands(out io.Writer, results []branchworktree.Result) error {
	heading := "\nTo remove a kept workspace yourself, once you don't need its work. Git refuses " +
		"a folder with uncommitted changes unless you add --force, which deletes them:\n"
	for _, result := range results {
		if result.Remove == "" {
			continue
		}
		if _, err := fmt.Fprintf(out, "%s  %s\n", heading, result.Remove); err != nil {
			return err
		}
		heading = ""
	}
	return nil
}

func PruneExpired(
	ctx context.Context,
	globalFlags *flags.GlobalFlags,
	options PruneOptions,
) ([]PruneResult, error) {
	devsyConfig, err := config.LoadConfig(globalFlags.Context, globalFlags.Provider)
	if err != nil {
		return nil, err
	}
	workspaces, err := workspace2.List(ctx, devsyConfig, true, globalFlags.Owner)
	if err != nil {
		return nil, err
	}

	run := &pruner{
		globalFlags: globalFlags, devsyConfig: devsyConfig, options: options,
		agents: agentprobe.Default(devsyConfig.DefaultContext),
	}
	results := []PruneResult{}
	var failures []error
	for _, entry := range workspaces {
		if entry.IsPlatform() || !workspace2.Expired(entry, time.Now()) ||
			!options.selects(entry.ID) {
			continue
		}
		result := PruneResult{
			Workspace: entry.ID,
			ExpiresAt: entry.ExpiresAt.Time,
			OnExpiry:  workspace2.ExpiryAction(entry),
		}
		result.Result, result.Detail, err = run.pruneWithin(ctx, entry)
		if err != nil {
			result.Result, result.Detail = pruneFailed, err.Error()
			failures = append(failures, fmt.Errorf("prune %s: %w", entry.ID, err))
		}
		results = append(results, result)
	}
	return results, errors.Join(failures...)
}

type pruner struct {
	globalFlags *flags.GlobalFlags
	devsyConfig *config.Config
	options     PruneOptions
	agents      agentprobe.Executor
}

func (o PruneOptions) selects(workspaceID string) bool {
	return len(o.Workspaces) == 0 || slices.Contains(o.Workspaces, workspaceID)
}

func (p *pruner) skipReason(action string, status client2.Status) string {
	if action == workspace2.OnExpiryStop && status != client2.StatusRunning {
		return "not running"
	}
	if p.options.DryRun {
		return "dry run, would " + action
	}
	return ""
}

func (p *pruner) pruneWithin(
	ctx context.Context,
	entry *provider.Workspace,
) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, pruneTimeout)
	defer cancel()
	return p.prune(ctx, entry)
}

func (p *pruner) stillExpired(entry *provider.Workspace, action string) func() error {
	return func() error {
		current, err := provider.LoadWorkspaceConfig(entry.Context, entry.ID)
		if err != nil {
			return err
		}
		if current.UID != entry.UID || !workspace2.Expired(current, time.Now()) ||
			workspace2.ExpiryAction(current) != action {
			return errExpiryChanged
		}
		return nil
	}
}

func (p *pruner) prune(ctx context.Context, entry *provider.Workspace) (string, string, error) {
	client, err := workspace2.Get(ctx, workspace2.GetOptions{
		DevsyConfig: p.devsyConfig, Args: []string{entry.ID}, Owner: p.globalFlags.Owner,
	})
	if err != nil {
		return "", "", err
	}
	status, err := client.Status(ctx, client2.StatusOptions{})
	if err != nil {
		return "", "", err
	}
	if reason := p.busy(ctx, entry, status); reason != "" {
		return pruneSkipped, reason, nil
	}
	action := workspace2.ExpiryAction(entry)
	effective := action
	if p.options.StopOnly {
		effective = workspace2.OnExpiryStop
	}
	if reason := p.skipReason(effective, status); reason != "" {
		return pruneSkipped, reason, nil
	}
	if effective == workspace2.OnExpiryDelete {
		return p.delete(ctx, entry)
	}
	quiet := *p.globalFlags
	quiet.NoStatus = true
	stop := &StopCmd{GlobalFlags: &quiet, stillWanted: p.stillExpired(entry, action)}
	err = stop.Run(ctx, p.devsyConfig, client)
	if errors.Is(err, errExpiryChanged) {
		return pruneSkipped, errExpiryChanged.Error(), nil
	}
	if err != nil {
		return "", "", err
	}
	return pruneStopped, "", nil
}

func (p *pruner) busy(
	ctx context.Context,
	entry *provider.Workspace,
	current client2.Status,
) string {
	if current == client2.StatusBusy || workspace2.StartInProgress(entry.Context, entry.ID) {
		return "busy"
	}
	if current != client2.StatusRunning {
		return ""
	}
	if task := agentprobe.Working(ctx, p.agents, entry.ID); task != "" {
		return "agent task " + task + " is working"
	}
	return ""
}

func (p *pruner) delete(ctx context.Context, entry *provider.Workspace) (string, string, error) {
	log.Warnf("deleting expired workspace %s, which was set to be deleted on expiry", entry.ID)
	_, err := workspace2.Delete(ctx, workspace2.DeleteOptions{
		DevsyConfig:    p.devsyConfig,
		Args:           []string{entry.ID},
		Owner:          p.globalFlags.Owner,
		IgnoreNotFound: true,
		StillWanted:    p.stillExpired(entry, workspace2.OnExpiryDelete),
	})
	if errors.Is(err, errExpiryChanged) {
		return pruneSkipped, err.Error(), nil
	}
	if err != nil {
		return "", "", err
	}
	return pruneDeleted, "", nil
}
