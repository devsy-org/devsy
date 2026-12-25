package feature

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/blang/semver/v4"
	"github.com/devsy-org/devsy/cmd/flags"
	pkgfeature "github.com/devsy-org/devsy/internal/devcontainer/feature"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/table"
	devconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/spf13/cobra"
)

const (
	tagLatest          = "latest"
	noFeaturesMessage  = "No features found."
	allUpToDateMessage = "All features are up to date."
)

// OutdatedCmd checks for newer versions of installed devcontainer features.
type OutdatedCmd struct {
	*flags.GlobalFlags

	WorkspaceFolder string
	Config          string
}

// NewOutdatedCmd creates a new outdated command.
func NewOutdatedCmd(f *flags.GlobalFlags) *cobra.Command {
	cmd := &OutdatedCmd{GlobalFlags: f}
	outdatedCmd := &cobra.Command{
		Use:   "outdated",
		Short: "Check for newer versions of installed devcontainer features",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return cmd.Run(cobraCmd.Context())
		},
	}

	cliflags.Add(
		outdatedCmd,
		cliflags.String(
			&cmd.WorkspaceFolder,
			names.WorkspaceFolder,
			"",
			"Path to the workspace folder",
		),
		cliflags.String(&cmd.Config, names.Config, "", "Path to a specific devcontainer.json"),
	)

	return outdatedCmd
}

// Run runs the command logic.
func (cmd *OutdatedCmd) Run(ctx context.Context) error {
	parsedConfig, err := cmd.loadConfig(ctx)
	if err != nil {
		return err
	}

	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}

	var outdated []outdatedEntry
	if len(parsedConfig.Features) > 0 {
		outdated = checkOutdatedFeatures(parsedConfig.Features, readLocked(parsedConfig.Origin))
	}
	if mode == output.ModeJSON {
		return printOutdatedJSON(os.Stdout, outdated)
	}

	switch {
	case len(parsedConfig.Features) == 0:
		_, _ = fmt.Fprintln(os.Stdout, noFeaturesMessage)
	case len(outdated) == 0:
		_, _ = fmt.Fprintln(os.Stdout, allUpToDateMessage)
	default:
		printOutdatedTable(outdated)
	}
	return nil
}

func printOutdatedJSON(w io.Writer, outdated []outdatedEntry) error {
	sortOutdated(outdated)
	entries := make([]outdatedJSON, 0, len(outdated))
	for _, entry := range outdated {
		entries = append(entries, outdatedJSON{
			Feature: entry.repo,
			Current: entry.current,
			Wanted:  entry.wanted,
			Latest:  entry.latest,
		})
	}
	return json.NewEncoder(w).Encode(entries)
}

type outdatedJSON struct {
	Feature string `json:"feature"`
	Current string `json:"current"`
	Wanted  string `json:"wanted"`
	Latest  string `json:"latest"`
}

func sortOutdated(outdated []outdatedEntry) {
	sort.Slice(outdated, func(i, j int) bool {
		return outdated[i].repo < outdated[j].repo
	})
}

func (cmd *OutdatedCmd) loadConfig(ctx context.Context) (*devconfig.DevContainerConfig, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	workspaceFolder := cmd.WorkspaceFolder
	if workspaceFolder == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("get working directory: %w", err)
		}
		workspaceFolder = cwd
	}

	workspaceFolder, err := filepath.Abs(workspaceFolder)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace folder: %w", err)
	}

	var parsedConfig *devconfig.DevContainerConfig
	if cmd.Config != "" {
		parsedConfig, err = devconfig.ParseDevContainerJSONFile(ctx, cmd.Config)
	} else {
		parsedConfig, err = devconfig.ParseDevContainerJSON(
			ctx,
			workspaceFolder,
			"",
		)
	}
	if err != nil {
		return nil, fmt.Errorf("parse devcontainer config: %w", err)
	}
	if parsedConfig == nil {
		return nil, fmt.Errorf("no devcontainer configuration found in %s", workspaceFolder)
	}

	return parsedConfig, nil
}

func printOutdatedTable(outdated []outdatedEntry) {
	sortOutdated(outdated)

	rows := make([][]string, 0, len(outdated))
	for _, entry := range outdated {
		rows = append(rows, []string{entry.repo, entry.current, entry.wanted, entry.latest})
	}

	table.Print([]string{"Feature", "Current", "Wanted", "Latest"}, rows)
}

type outdatedEntry struct {
	id      string
	repo    string
	pin     string
	current string
	wanted  string
	latest  string
}

func readLocked(configOrigin string) map[string]pkgfeature.LockedFeature {
	lf, err := pkgfeature.ReadLockfile(pkgfeature.LockfilePath(configOrigin))
	if err != nil {
		log.Warnf("ignoring unreadable devcontainer lockfile: %v", err)
		return nil
	}
	return lf.Features
}

func checkOutdatedFeatures(
	features map[string]any,
	locked map[string]pkgfeature.LockedFeature,
) []outdatedEntry {
	var results []outdatedEntry
	for featureID := range features {
		entry, ok := checkFeatureVersion(featureID, locked[featureID].Version)
		if ok {
			results = append(results, entry)
		}
	}
	return results
}

func parseFeatureTag(featureID string) (name.Tag, bool) {
	ref, err := name.ParseReference(featureID)
	if err != nil {
		log.Debugf("failed to parse feature reference %s: %v", featureID, err)
		return name.Tag{}, false
	}

	tag, ok := ref.(name.Tag)
	return tag, ok
}

func checkFeatureVersion(featureID, locked string) (outdatedEntry, bool) {
	if !pkgfeature.IsOCIFeatureID(featureID) {
		return outdatedEntry{}, false
	}

	tag, ok := parseFeatureTag(featureID)
	if !ok {
		return outdatedEntry{}, false
	}

	repo := tag.Repository
	tags, err := remote.List(repo, remote.WithAuthFromKeychain(authn.DefaultKeychain))
	if err != nil {
		log.Warnf("failed to list tags for %s: %v", repo.Name(), err)
		return outdatedEntry{}, false
	}

	entry, ok := compareVersions(tag.TagStr(), locked, tags)
	entry.id = featureID
	entry.repo = repo.Name()
	return entry, ok
}

func compareVersions(pin, locked string, tags []string) (outdatedEntry, bool) {
	if pin == tagLatest {
		pin = ""
	}
	latest, wanted := highestVersion(tags, ""), pinnedVersion(tags, pin)
	if latest == "" || wanted == "" {
		return outdatedEntry{}, false
	}

	current := locked
	if current == "" {
		current = wanted
	}

	if !newer(latest, current) {
		return outdatedEntry{}, false
	}
	return outdatedEntry{pin: pin, current: current, wanted: wanted, latest: latest}, true
}

func pinnedVersion(tags []string, pin string) string {
	if pin == "" {
		return highestVersion(tags, "")
	}
	if _, err := parseSemver(pin); err != nil {
		return ""
	}
	if wanted := highestVersion(tags, pin); wanted != "" {
		return wanted
	}
	return pin
}

func newer(candidate, current string) bool {
	candidateVersion, candidateErr := parseSemver(candidate)
	currentVersion, currentErr := parseSemver(current)
	return candidateErr == nil && currentErr == nil && candidateVersion.GT(currentVersion)
}

func highestVersion(tags []string, pin string) string {
	var bestTag string
	for _, t := range tags {
		if eligibleTag(t, pin) && preferredTag(t, bestTag) {
			bestTag = t
		}
	}
	return bestTag
}

func eligibleTag(tag, pin string) bool {
	if pin != "" && tag != pin && !strings.HasPrefix(tag, pin+".") {
		return false
	}
	version, err := parseSemver(tag)
	return err == nil && (pin != "" || len(version.Pre) == 0)
}

func preferredTag(candidate, best string) bool {
	if best == "" || newer(candidate, best) {
		return true
	}
	return !newer(best, candidate) && len(candidate) > len(best)
}

func raisedPin(entry outdatedEntry) (string, bool) {
	if entry.pin == "" || entry.latest == entry.pin ||
		strings.HasPrefix(entry.latest, entry.pin+".") {
		return "", false
	}
	parts := strings.Split(entry.latest, ".")
	if precision := len(strings.Split(entry.pin, ".")); precision < len(parts) {
		parts = parts[:precision]
	}
	return strings.Join(parts, "."), true
}

// parseSemver parses a version string that may be a bare major ("1"),
// major.minor ("1.21"), or full semver ("1.21.0").
func parseSemver(tag string) (semver.Version, error) {
	parts := strings.Split(tag, ".")
	switch len(parts) {
	case 1:
		// Bare major version like "1" or "20"
		tag += ".0.0"
	case 2:
		// Major.minor like "1.21"
		tag += ".0"
	}
	return semver.Parse(tag)
}
