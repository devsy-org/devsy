package feature

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	pkgfeature "github.com/devsy-org/devsy/internal/devcontainer/feature"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	devconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/spf13/cobra"
)

// UpgradeCmd upgrades devcontainer feature versions to the latest available.
type UpgradeCmd struct {
	*flags.GlobalFlags

	WorkspaceFolder string
	Config          string
	DryRun          bool
}

// NewUpgradeCmd creates a new upgrade command.
func NewUpgradeCmd(f *flags.GlobalFlags) *cobra.Command {
	cmd := &UpgradeCmd{GlobalFlags: f}
	upgradeCmd := &cobra.Command{
		Use:   "upgrade [feature...]",
		Short: "Upgrade devcontainer feature versions to the latest available",
		Long: `Upgrade devcontainer feature versions to the latest available.

The lockfile is refreshed to the newest release each version in
devcontainer.json allows. A version in devcontainer.json changes only when a
newer release falls outside it, and keeps the same precision. Pass feature
names to upgrade only those features, or none to upgrade all of them.`,
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.Run(cobraCmd.Context(), args)
		},
	}

	cliflags.Add(
		upgradeCmd,
		cliflags.String(
			&cmd.WorkspaceFolder,
			names.WorkspaceFolder,
			"",
			"Path to the workspace folder",
		),
		cliflags.String(&cmd.Config, names.Config, "", "Path to a specific devcontainer.json"),
		cliflags.Bool(&cmd.DryRun, names.DryRun, false, "Preview upgrades without applying them"),
	)

	return upgradeCmd
}

// Run runs the command logic.
func (cmd *UpgradeCmd) Run(ctx context.Context, targets []string) error {
	parsedConfig, err := cmd.loadConfig(ctx)
	if err != nil {
		return err
	}

	if len(parsedConfig.Features) == 0 {
		_, _ = fmt.Fprintln(os.Stdout, noFeaturesMessage)
		return nil
	}

	locked := readLocked(parsedConfig.Origin)
	outdated := cmd.findUpgradeable(parsedConfig.Features, targets, locked)

	if cmd.DryRun {
		if len(outdated) == 0 {
			_, _ = fmt.Fprintln(os.Stdout, allUpToDateMessage)
			return nil
		}
		printOutdatedTable(outdated)
		return nil
	}

	if _, err := os.Stat(pkgfeature.LockfilePath(parsedConfig.Origin)); err != nil {
		return cmd.upgradeConfig(parsedConfig.Origin, outdated)
	}
	return cmd.upgradeLocked(ctx, parsedConfig.Origin, targets, outdated)
}

func (cmd *UpgradeCmd) upgradeConfig(configPath string, outdated []outdatedEntry) error {
	raised := 0
	for _, entry := range outdated {
		if _, ok := raisedPin(entry); ok {
			raised++
		}
	}
	if raised == 0 {
		_, _ = fmt.Fprintln(os.Stdout, allUpToDateMessage)
		return nil
	}
	if err := cmd.applyUpgrades(configPath, outdated); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(os.Stdout, "Upgraded %d feature(s).\n", raised)
	return nil
}

func (cmd *UpgradeCmd) upgradeLocked(
	ctx context.Context,
	configPath string,
	targets []string,
	outdated []outdatedEntry,
) error {
	locked := readLocked(configPath)
	//nolint:gosec // G304 -- configPath is from parsed devcontainer config
	original, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read config file: %w", err)
	}
	if err := cmd.applyUpgrades(configPath, outdated); err != nil {
		return err
	}
	if err := cmd.refreshLockfile(ctx, targets); err != nil {
		//nolint:gosec // G306 -- matching existing file permissions in the codebase
		restoreErr := os.WriteFile(configPath, original, 0o644)
		return errors.Join(fmt.Errorf("refresh lockfile: %w", err), restoreErr)
	}
	reportUpgrades(locked, readLocked(configPath))
	return nil
}

func (cmd *UpgradeCmd) refreshLockfile(ctx context.Context, targets []string) error {
	parsedConfig, err := cmd.loadConfig(ctx)
	if err != nil {
		return err
	}
	return pkgfeature.RefreshLockfile(ctx, parsedConfig, targetFilter(targets))
}

func targetFilter(targets []string) func(string) bool {
	targetSet := make(map[string]bool, len(targets))
	for _, t := range targets {
		targetSet[normalizeFeatureRef(t)] = true
	}
	return func(featureID string) bool {
		return len(targetSet) == 0 || matchesTarget(featureID, targetSet)
	}
}

func reportUpgrades(before, after map[string]pkgfeature.LockedFeature) {
	changed := 0
	for _, id := range slices.Sorted(maps.Keys(after)) {
		old, existed := before[id]
		if existed && old.Integrity == after[id].Integrity {
			continue
		}
		changed++
		if existed {
			_, _ = fmt.Fprintf(os.Stdout, "%s: %s -> %s\n", id, old.Version, after[id].Version)
		} else {
			_, _ = fmt.Fprintf(os.Stdout, "%s: locked %s\n", id, after[id].Version)
		}
	}
	if changed == 0 {
		_, _ = fmt.Fprintln(os.Stdout, allUpToDateMessage)
	}
}

func (cmd *UpgradeCmd) loadConfig(ctx context.Context) (*devconfig.DevContainerConfig, error) {
	loader := &OutdatedCmd{
		GlobalFlags:     cmd.GlobalFlags,
		WorkspaceFolder: cmd.WorkspaceFolder,
		Config:          cmd.Config,
	}
	return loader.loadConfig(ctx)
}

func (cmd *UpgradeCmd) findUpgradeable(
	features map[string]any,
	targets []string,
	locked map[string]pkgfeature.LockedFeature,
) []outdatedEntry {
	wanted := targetFilter(targets)
	selected := map[string]any{}
	for featureID, options := range features {
		if wanted(featureID) {
			selected[featureID] = options
		}
	}
	return checkOutdatedFeatures(selected, locked)
}

// normalizeFeatureRef strips the tag from a feature reference for matching.
func normalizeFeatureRef(ref string) string {
	if candidate, _, found := strings.CutLast(ref, ":"); found && strings.Contains(candidate, "/") {
		return candidate
	}
	return ref
}

// matchesTarget checks if a feature ID matches any of the target refs.
func matchesTarget(featureID string, targets map[string]bool) bool {
	normalized := normalizeFeatureRef(featureID)
	return targets[normalized] || targets[featureID]
}

func (cmd *UpgradeCmd) applyUpgrades(configPath string, outdated []outdatedEntry) error {
	//nolint:gosec // G304 -- configPath is from parsed devcontainer config
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read config file: %w", err)
	}

	content := string(raw)
	rewritten := 0
	for _, entry := range outdated {
		pin, ok := raisedPin(entry)
		if !ok {
			continue
		}
		updated := normalizeFeatureRef(entry.id) + ":" + pin
		content = strings.ReplaceAll(content, `"`+entry.id+`"`, `"`+updated+`"`)
		log.Infof("upgraded %s to %s in devcontainer.json", entry.id, updated)
		rewritten++
	}
	if rewritten == 0 {
		return nil
	}

	//nolint:gosec // G306 -- matching existing file permissions in the codebase
	if err := os.WriteFile(configPath, []byte(content), 0o644); err != nil {
		return fmt.Errorf("write config file: %w", err)
	}
	return nil
}
