package feature

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/extract"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/spf13/cobra"
)

type PackageCmd struct {
	*flags.GlobalFlags

	Target                 string
	OutputFolder           string
	ForceCleanOutputFolder bool
}

type packageResult struct {
	FeatureID  string `json:"featureId"`
	Version    string `json:"version"`
	Filename   string `json:"filename"`
	OutputPath string `json:"outputPath"`
}

func NewPackageCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &PackageCmd{GlobalFlags: globalFlags}
	packageCmd := &cobra.Command{
		Use:   "package",
		Short: "Package feature source directories into OCI-compliant tarballs",
		Long: `Package feature source directories into OCI-compliant tarballs.

Find subdirectories of the target directory that contain
devcontainer-feature.json and write a devcontainer-feature-<id>.tgz archive
for each.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(_ *cobra.Command, _ []string) error {
			return cmd.Run()
		},
	}

	cliflags.Add(
		packageCmd,
		cliflags.String(
			&cmd.Target,
			names.Target,
			"",
			"Path to directory containing feature source subdirectories",
		),
		cliflags.String(
			&cmd.OutputFolder,
			names.OutputFolder,
			".",
			"Where to write the .tgz files",
		),
		cliflags.Bool(
			&cmd.ForceCleanOutputFolder,
			names.ForceCleanOutputFolder,
			false,
			"Clean output folder before writing",
		),
	)
	_ = packageCmd.MarkFlagRequired(names.Target)

	return packageCmd
}

func (cmd *PackageCmd) Run() error {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}

	target, err := filepath.Abs(cmd.Target)
	if err != nil {
		return fmt.Errorf("resolve target path: %w", err)
	}

	outputFolder, err := cmd.prepareOutputFolder()
	if err != nil {
		return err
	}

	features, err := discoverLocalFeatures(target, "read target directory", warnSkippedFeature)
	if err != nil {
		return err
	}

	var results []packageResult
	for _, feat := range features {
		result, pkgErr := cmd.packageFeature(feat, target, outputFolder)
		if pkgErr != nil {
			return pkgErr
		}
		results = append(results, result)
	}

	if mode == output.ModeJSON {
		return writeJSON(os.Stdout, results)
	}

	return cmd.printResults(results)
}

func (cmd *PackageCmd) prepareOutputFolder() (string, error) {
	outputFolder, err := filepath.Abs(cmd.OutputFolder)
	if err != nil {
		return "", fmt.Errorf("resolve output folder: %w", err)
	}

	if cmd.ForceCleanOutputFolder {
		if err := os.RemoveAll(outputFolder); err != nil {
			return "", fmt.Errorf("clean output folder: %w", err)
		}
	}

	// #nosec G301 -- output directory needs to be accessible
	if err := os.MkdirAll(outputFolder, 0o755); err != nil {
		return "", fmt.Errorf("create output folder: %w", err)
	}

	return outputFolder, nil
}

var validFeatureID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func warnSkippedFeature(name string, err error) {
	log.Warnf("skipping %s: %v", name, err)
}

func validateFeatureSource(feat localFeature, featureDir string) error {
	if !validFeatureID.MatchString(feat.config.ID) {
		return fmt.Errorf(
			"invalid feature ID %q: must match [a-z0-9][a-z0-9-]*", feat.config.ID,
		)
	}

	if feat.config.ID != feat.dir {
		return fmt.Errorf(
			"feature ID %q does not match directory name %q", feat.config.ID, feat.dir,
		)
	}

	if feat.config.Version == "" {
		return fmt.Errorf(
			"feature %q is missing required property \"version\"", feat.config.ID,
		)
	}

	if feat.config.Name == "" {
		return fmt.Errorf(
			"feature %q is missing required property \"name\"", feat.config.ID,
		)
	}

	installPath := filepath.Join(featureDir, "install.sh")
	if _, err := os.Stat(installPath); err != nil {
		return fmt.Errorf("feature %q is missing install.sh", feat.config.ID)
	}

	return nil
}

func (cmd *PackageCmd) packageFeature(
	feat localFeature, targetDir, outputFolder string,
) (packageResult, error) {
	featureDir := filepath.Join(targetDir, feat.dir)

	if err := validateFeatureSource(feat, featureDir); err != nil {
		return packageResult{}, err
	}

	filename := fmt.Sprintf("devcontainer-feature-%s.tgz", feat.config.ID)
	outputPath := filepath.Join(outputFolder, filename)

	tmpFile, err := os.CreateTemp(outputFolder, ".devcontainer-feature-*.tgz.tmp")
	if err != nil {
		return packageResult{}, fmt.Errorf("create temp file for %s: %w", filename, err)
	}
	tmpPath := tmpFile.Name()

	if err := extract.WriteTar(tmpFile, featureDir, true); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return packageResult{}, fmt.Errorf("create tar for %s: %w", feat.config.ID, err)
	}

	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return packageResult{}, fmt.Errorf("close archive %s: %w", filename, err)
	}

	if err := os.Rename(tmpPath, outputPath); err != nil {
		_ = os.Remove(tmpPath)
		return packageResult{}, fmt.Errorf("finalize archive %s: %w", filename, err)
	}

	return packageResult{
		FeatureID:  feat.config.ID,
		Version:    feat.config.Version,
		Filename:   filename,
		OutputPath: outputPath,
	}, nil
}

func (cmd *PackageCmd) printResults(results []packageResult) error {
	w := os.Stdout
	_, _ = fmt.Fprintln(w, "Packaged dev container features:")
	rows := make([][]string, 0, len(results))
	for _, r := range results {
		version := r.Version
		if version == "" {
			version = "(no version)"
		}
		rows = append(rows, []string{r.FeatureID, version, r.OutputPath})
	}
	table.Print([]string{"Feature ID", "Version", "Output Path"}, rows)
	_, _ = fmt.Fprintf(w, "\nTotal: %d feature(s) packaged\n", len(results))
	return nil
}
