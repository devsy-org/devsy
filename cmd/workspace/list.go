package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/config"
	cliflags "github.com/devsy-org/devsy/pkg/flags"
	"github.com/devsy-org/devsy/pkg/flags/names"
	"github.com/devsy-org/devsy/pkg/output"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/table"
	"github.com/devsy-org/devsy/pkg/telemetry"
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

	workspaces, err := workspace.List(ctx, devsyConfig, cmd.SkipPlatform, cmd.Owner)
	if err != nil {
		return err
	}

	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	switch mode {
	case output.ModeJSON:
		if err := printJSONWorkspaces(devsyConfig, workspaces); err != nil {
			return err
		}
	case output.ModePlain:
		printPlainWorkspaces(workspaces)
	}

	return nil
}

func sortWorkspacesByLastUsed(workspaces []*provider.Workspace) {
	sort.SliceStable(workspaces, func(i, j int) bool {
		return workspaces[i].LastUsedTimestamp.Unix() > workspaces[j].LastUsedTimestamp.Unix()
	})
}

func printJSONWorkspaces(devsyConfig *config.Config, workspaces []*provider.Workspace) error {
	sortWorkspacesByLastUsed(workspaces)
	entries := provider.NewWorkspaceListEntries(workspaces)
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

func printPlainWorkspaces(workspaces []*provider.Workspace) {
	sortWorkspacesByLastUsed(workspaces)
	showExpiry := slices.ContainsFunc(workspaces, func(entry *provider.Workspace) bool {
		return entry.ExpiresAt != nil
	})
	tableEntries := [][]string{}
	for _, entry := range workspaces {
		name := workspaceListName(entry)
		row := []string{
			name,
			entry.Source.String(),
			entry.Machine.ID,
			entry.Provider.Name,
			entry.IDE.Name,
			time.Since(entry.LastUsedTimestamp.Time).Round(1 * time.Second).String(),
			time.Since(entry.CreationTimestamp.Time).Round(1 * time.Second).String(),
			fmt.Sprintf("%t", entry.IsPlatform()),
		}
		if showExpiry {
			row = append(row, workspaceExpiry(entry, time.Now()))
		}
		tableEntries = append(tableEntries, row)
	}

	headers := []string{
		"Name",
		"Source",
		"Machine",
		"Provider",
		"IDE",
		"Last Used",
		"Age",
		"Platform",
	}
	if showExpiry {
		headers = append(headers, "Expires")
	}
	table.Print(headers, tableEntries)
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
