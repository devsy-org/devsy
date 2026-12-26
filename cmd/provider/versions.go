package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

// VersionsCmd holds the cmd flags for `provider versions`.
type VersionsCmd struct {
	*flags.GlobalFlags
	IncludePrerelease bool
	NoCache           bool
}

// NewVersionsCmd creates the cobra command for `provider versions`.
func NewVersionsCmd(f *flags.GlobalFlags) *cobra.Command {
	cmd := &VersionsCmd{GlobalFlags: f}
	versionsCmd := &cobra.Command{
		Use:   "versions [name]",
		Short: "List upstream versions for a provider",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
			if err != nil {
				return err
			}
			name, err := resolveProviderName(args, devsyConfig.Current().DefaultProvider)
			if err != nil {
				return err
			}
			versions, err := workspace.ListProviderVersions(
				devsyConfig,
				name,
				provider.ListVersionsOptions{
					UseCache:          !cmd.NoCache,
					IncludePrerelease: cmd.IncludePrerelease,
				},
			)
			if err != nil {
				return fmt.Errorf("list versions for %s: %w", name, err)
			}
			mode, err := output.ResolveMode(cmd.ResultFormat)
			if err != nil {
				return err
			}
			if mode == output.ModeJSON {
				return json.NewEncoder(os.Stdout).Encode(versions)
			}
			return renderVersionsTable(os.Stdout, versions)
		},
		ValidArgsFunction: completeProviderName(cmd),
	}
	cliflags.Add(versionsCmd,
		cliflags.Bool(&cmd.IncludePrerelease, names.Prerelease, false, "Include prereleases"),
		cliflags.Bool(&cmd.NoCache, names.NoCache, false, "Bypass the version cache"),
	)
	return versionsCmd
}

func completeProviderName(
	cmd *VersionsCmd,
) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(rootCmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return completion.GetProviderSuggestions(
			rootCmd,
			completion.SuggestionRequest{
				Context:    cmd.Context,
				Provider:   cmd.Provider,
				Args:       args,
				ToComplete: toComplete,
				Owner:      cmd.Owner,
			},
		)
	}
}

func versionStatus(v provider.ProviderVersion) string {
	status := ""
	if v.Current {
		status = "current"
	} else if v.Prerelease {
		status = "prerelease"
	}
	if !v.Incompatible() {
		return status
	}
	needs := "needs Devsy " + v.Requires
	if status == "" {
		return needs
	}
	return status + ", " + needs
}

func renderVersionsTable(w io.Writer, versions []provider.ProviderVersion) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "TAG\tPUBLISHED\tSTATUS"); err != nil {
		return err
	}
	for _, v := range versions {
		status := versionStatus(v)
		if _, err := fmt.Fprintf(
			tw,
			"%s\t%s\t%s\n",
			v.Tag,
			v.PublishedAt.Format("2006-01-02"),
			status,
		); err != nil {
			return err
		}
	}
	return tw.Flush()
}
