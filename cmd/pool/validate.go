package pool

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/specbuild"
	"github.com/spf13/cobra"
)

const checkSourceFlag = "check-source"

type ValidateCmd struct {
	*flags.GlobalFlags

	File        string
	CheckSource string
}

type validateResult struct {
	Name          string   `json:"name"`
	PolicyVersion string   `json:"policyVersion"`
	ConfigVersion string   `json:"configVersion"`
	SourceChecked bool     `json:"sourceChecked,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
}

func NewValidateCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &ValidateCmd{GlobalFlags: globalFlags}
	validateCmd := &cobra.Command{
		Use:   "validate",
		Short: "Check a pool file and print its policy and config versions",
		Long: `Check a pool file and print its policy and config versions.

The policy version covers what governs a workspace. The config version covers
the whole file, including capacity and audit settings.

Use --check-source DIR to check a local working tree's dev container too.
This reads local files, including uncommitted changes. It does not clone
or build the project, run commands, or check that DIR matches the pool ref.

A pool file must hold no secrets. Env values, command arguments and provider
options are kept as written and feed the policy version. Keep keys in a secret
store and reference them from a credential grant as TYPE:SOURCE/NAME, for
example sops:pool/API_KEY.`,
		Args: cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			if cobraCmd.Flags().Changed(checkSourceFlag) && cmd.CheckSource == "" {
				return errors.New("--check-source requires a directory")
			}
			return cmd.Run(cobraCmd.OutOrStdout())
		},
	}
	validateCmd.Flags().StringVarP(&cmd.File, names.File, "f", "pool.yaml", "Path to the pool file")
	validateCmd.Flags().StringVar(&cmd.CheckSource, checkSourceFlag, "",
		"Also check the dev container in this local source directory without building it")
	return validateCmd
}

func (cmd *ValidateCmd) Run(w io.Writer) error {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	p, err := poolconfig.Load(cmd.File)
	if err != nil {
		return err
	}
	policy, err := p.PolicyVersion()
	if err != nil {
		return err
	}
	config, err := p.ConfigVersion()
	if err != nil {
		return err
	}
	result := validateResult{Name: p.Metadata.Name, PolicyVersion: policy, ConfigVersion: config}
	if cmd.CheckSource != "" {
		if err := result.checkSource(p.Spec, cmd.CheckSource); err != nil {
			return err
		}
	}
	if mode == output.ModeJSON {
		return json.NewEncoder(w).Encode(result)
	}
	return result.writeText(w)
}

func (result *validateResult) checkSource(spec poolconfig.Spec, dir string) error {
	root, err := filepath.Abs(dir)
	if err != nil {
		return errors.New("could not resolve the local source directory")
	}
	req, err := egressRequest(spec)
	if err != nil {
		return err
	}
	req.WorkspaceRoot, req.SourceDir = root, root
	req.Warn = func(message string) { result.Warnings = append(result.Warnings, message) }
	if err := specbuild.CheckSource(req); err != nil {
		return fmt.Errorf("check local dev container: %w", err)
	}
	result.SourceChecked = true
	return nil
}

func (result validateResult) writeText(w io.Writer) error {
	_, err := fmt.Fprintf(
		w,
		"pool %s is valid\npolicy version: %s\nconfig version: %s\n",
		result.Name,
		result.PolicyVersion,
		result.ConfigVersion,
	)
	if err != nil || !result.SourceChecked {
		return err
	}
	for _, warning := range result.Warnings {
		if _, err := fmt.Fprintln(w, "warning:", warning); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(
		w,
		"Local dev container passed the configuration checks. No image was built.",
	)
	return err
}
