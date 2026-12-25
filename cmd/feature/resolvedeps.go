package feature

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/devcontainer/feature"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/spf13/cobra"
)

type ResolveDepsCmd struct {
	*flags.GlobalFlags

	WorkspaceFolder string
	Config          string
}

type resolvedFeature struct {
	ID            string         `json:"id"`
	Version       string         `json:"version,omitempty"`
	Dependencies  []string       `json:"dependencies,omitempty"`
	InstallsAfter []string       `json:"installsAfter,omitempty"`
	Options       map[string]any `json:"options,omitempty"`
}

func NewResolveDepsCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &ResolveDepsCmd{GlobalFlags: globalFlags}
	resolveDepsCmd := &cobra.Command{
		Use:   "resolve-dependencies",
		Short: "Resolve feature install order from a devcontainer.json",
		Long: `Resolve feature install order from a devcontainer.json.

Read the file and print the install order from its dependency and ordering
declarations.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return cmd.runWithContext(cobraCmd.Context())
		},
	}

	cliflags.Add(
		resolveDepsCmd,
		cliflags.String(
			&cmd.WorkspaceFolder,
			names.WorkspaceFolder,
			"",
			"Path to workspace containing devcontainer.json",
		),
		cliflags.String(
			&cmd.Config,
			names.Config,
			"",
			"Path to specific devcontainer.json (optional)",
		),
	)
	_ = resolveDepsCmd.MarkFlagRequired(names.WorkspaceFolder)

	return resolveDepsCmd
}

func (cmd *ResolveDepsCmd) Run() error {
	return cmd.runWithContext(context.Background())
}

func (cmd *ResolveDepsCmd) runWithContext(ctx context.Context) error {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}

	devContainerConfig, err := cmd.loadConfig(ctx)
	if err != nil {
		return fmt.Errorf("load devcontainer config: %w", err)
	}

	if devContainerConfig == nil {
		return fmt.Errorf(
			"no devcontainer.json found in workspace %q", cmd.WorkspaceFolder,
		)
	}

	if len(devContainerConfig.Features) == 0 {
		return cmd.printEmpty(mode)
	}

	sorted, err := feature.ResolveFeatureOrderWithContext(ctx, devContainerConfig)
	if err != nil {
		return fmt.Errorf("resolve feature order: %w", err)
	}

	resolved := buildResolvedList(sorted)

	if mode == output.ModeJSON {
		return writeJSON(os.Stdout, resolved)
	}
	return cmd.printText(resolved)
}

func (cmd *ResolveDepsCmd) printEmpty(mode string) error {
	if mode == output.ModeJSON {
		_, err := fmt.Fprintln(os.Stdout, "[]")
		return err
	}
	_, err := fmt.Fprintln(os.Stdout, "No features declared in devcontainer.json")
	return err
}

func buildResolvedList(sorted []*config.FeatureSet) []resolvedFeature {
	resolved := make([]resolvedFeature, 0, len(sorted))
	for _, fs := range sorted {
		rf := resolvedFeature{
			ID:      fs.ConfigID,
			Version: fs.Version,
		}
		if fs.Config != nil {
			for dep := range fs.Config.DependsOn {
				rf.Dependencies = append(rf.Dependencies, dep)
			}
			rf.InstallsAfter = fs.Config.InstallsAfter
		}
		if opts, ok := fs.Options.(map[string]any); ok {
			rf.Options = opts
		}
		resolved = append(resolved, rf)
	}
	return resolved
}

func (cmd *ResolveDepsCmd) loadConfig(ctx context.Context) (*config.DevContainerConfig, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cmd.Config != "" {
		return config.ParseDevContainerJSONFile(ctx, cmd.Config)
	}

	absPath, err := filepath.Abs(cmd.WorkspaceFolder)
	if err != nil {
		return nil, err
	}

	return config.ParseDevContainerJSON(ctx, absPath, "")
}

func (cmd *ResolveDepsCmd) printText(resolved []resolvedFeature) error {
	_, _ = fmt.Fprintf(os.Stdout, "Feature install order (%d features):\n\n", len(resolved))
	headers := []string{"#", headerFeature, "Depends On", "Installs After"}
	var rows [][]string
	for i, rf := range resolved {
		version := rf.ID
		if rf.Version != "" {
			version = rf.ID + ":" + rf.Version
		}
		deps := strings.Join(rf.Dependencies, ", ")
		after := strings.Join(rf.InstallsAfter, ", ")
		rows = append(rows, []string{fmt.Sprintf("%d", i+1), version, deps, after})
	}
	table.Print(headers, rows)
	return nil
}
