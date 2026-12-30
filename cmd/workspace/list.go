package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/core"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

// ListCmd holds the configuration.
type ListCmd struct {
	*flags.GlobalFlags

	SkipPlatform bool
}

// NewListCmd creates a new destroy command.
func NewListCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &ListCmd{
		GlobalFlags: globalFlags,
	}
	listCmd := &cobra.Command{
		Use:         "list",
		Aliases:     []string{"ls"},
		Short:       "List workspaces",
		Args:        cobra.NoArgs,
		Annotations: telemetry.SkipInUIAnnotation(),
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return cmd.Run(cobraCmd.Context())
		},
	}

	cliflags.Add(
		listCmd,
		cliflags.Bool(
			&cmd.SkipPlatform,
			names.SkipPlatform,
			false,
			"Don't list platform workspaces",
		),
		cliflags.Bool(&cmd.SkipPlatform, names.SkipProAlias, false, "Don't list platform workspaces").
			Hidden(),
	)
	return listCmd
}

// Run runs the command logic.
func (cmd *ListCmd) Run(ctx context.Context) error {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}

	workspaces, err := core.List(ctx, devsyConfig, core.ListOptions{
		SkipPlatform: cmd.SkipPlatform,
		Owner:        cmd.Owner,
	})
	if err != nil {
		return err
	}

	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	failures := setupFailures(devsyConfig.DefaultContext, workspaces)
	switch mode {
	case output.ModeJSON:
		if err := printJSONWorkspaces(devsyConfig, workspaces, failures); err != nil {
			return err
		}
	case output.ModePlain:
		printPlainWorkspaces(devsyConfig.DefaultContext, workspaces, failures)
	}

	return nil
}

type listEntry struct {
	*provider.WorkspaceListEntry

	SetupFailure *workspacelogs.HookFailure `json:"setupFailure,omitempty"`
}

func setupFailures(
	contextName string,
	workspaces []*provider.Workspace,
) map[string]workspacelogs.HookFailure {
	store, err := workspacelogs.OpenDefaultForRead()
	if err != nil {
		return nil
	}
	uids := make([]string, 0, len(workspaces))
	for _, entry := range workspaces {
		uids = append(uids, entry.UID)
	}
	return store.LatestHookFailures(contextName, uids)
}

func listEntries(
	workspaces []*provider.Workspace,
	failures map[string]workspacelogs.HookFailure,
) []listEntry {
	if workspaces == nil {
		return nil
	}
	entries := make([]listEntry, 0, len(workspaces))
	for _, ws := range workspaces {
		entry := listEntry{WorkspaceListEntry: provider.NewWorkspaceListEntry(ws)}
		if failure, ok := failures[ws.UID]; ok {
			entry.SetupFailure = &failure
		}
		entries = append(entries, entry)
	}
	return entries
}

func printJSONWorkspaces(
	devsyConfig *config.Config,
	workspaces []*provider.Workspace,
	failures map[string]workspacelogs.HookFailure,
) error {
	entries := listEntries(workspaces, failures)
	for _, entry := range entries {
		masked := *entry.Workspace
		masked.Provider.Options = provider.MaskPasswordValues(
			masked.Provider.Options,
			provider.OptionDefinitionsFor(devsyConfig, masked.Provider.Name),
		)
		entry.Workspace = &masked
	}
	out, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	fmt.Print(string(out)) //nolint:forbidigo // CLI stdout output
	return nil
}

func workspaceListName(ws *provider.Workspace) string {
	label := ws.EffectiveDisplayName()
	if label == ws.ID {
		return ws.ID
	}
	return fmt.Sprintf("%s (%s)", label, ws.ID)
}

func printPlainWorkspaces(
	contextName string,
	workspaces []*provider.Workspace,
	failures map[string]workspacelogs.HookFailure,
) {
	if len(workspaces) == 0 {
		_, _ = os.Stdout.WriteString(
			"No workspaces found. Create one with devsy workspace up <source>.\n",
		)
		return
	}
	showExpiry := slices.ContainsFunc(workspaces, func(entry *provider.Workspace) bool {
		return entry.ExpiresAt != nil
	})
	now := time.Now()
	tableEntries := make([][]string, 0, len(workspaces))
	for _, entry := range workspaces {
		name := workspaceListName(entry)
		row := []string{
			name,
			entry.Source.String(),
			entry.Provider.Name,
			now.Sub(entry.LastUsedTimestamp.Time).Round(time.Second).String(),
		}
		if showExpiry {
			row = append(row, workspaceExpiry(entry, now))
		}
		if len(failures) > 0 {
			row = append(row, setupSummary(failures, entry.UID))
		}
		tableEntries = append(tableEntries, row)
	}

	headers := []string{
		"Name",
		"Source",
		"Provider",
		"Last Used",
	}
	if showExpiry {
		headers = append(headers, "Expires")
	}
	if len(failures) > 0 {
		headers = append(headers, "Setup")
	}
	table.Print(headers, tableEntries)
	if len(failures) == 0 {
		return
	}
	printSetupCommands(contextName, workspaces, failures)
}

func printSetupCommands(
	contextName string,
	workspaces []*provider.Workspace,
	failures map[string]workspacelogs.HookFailure,
) {
	for _, entry := range workspaces {
		if failure, ok := failures[entry.UID]; ok {
			command := shellescape.QuoteCommand([]string{
				"devsy", "--context", contextName, cmdWorkspace, "logs", entry.ID,
				"--source", "setup", "--run", failure.RunID,
			})
			_, _ = fmt.Fprintf(os.Stdout, "%s: %s\n", workspaceListName(entry), command)
		}
	}
}

func setupSummary(failures map[string]workspacelogs.HookFailure, uid string) string {
	failure, ok := failures[uid]
	if !ok {
		return ""
	}
	return failure.Hook + " failed"
}

func workspaceExpiry(entry *provider.Workspace, now time.Time) string {
	if entry.ExpiresAt == nil {
		return ""
	}
	value := entry.ExpiresAt.Format(time.RFC3339)
	if workspace.Expired(entry, now) {
		value = "overdue since " + value
	}
	if workspace.ExpiryAction(entry) == workspace.OnExpiryDelete {
		value += " (DELETE)"
	}
	return value
}
