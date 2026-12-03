package dependency

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/clierr"
	"github.com/devsy-org/devsy/pkg/dependencies"
	"github.com/devsy-org/devsy/pkg/flatpak"
	"github.com/devsy-org/devsy/pkg/output"
	"github.com/devsy-org/devsy/pkg/secrets"
	"github.com/spf13/cobra"
)

const (
	CommandName   = "dependency"
	InspectName   = "inspect"
	JSONFlag      = "json"
	providerFlag  = "for-provider"
	policyBlocked = "dependency_policy_blocked"
	invalidInput  = "invalid_dependency_inspection"
)

type inspectOptions struct {
	global      *flags.GlobalFlags
	forProvider string
}

func NewCommand(global *flags.GlobalFlags) *cobra.Command {
	group := &cobra.Command{
		Use: CommandName, Short: "Inspect saved provider dependencies",
		PersistentPreRun:  func(*cobra.Command, []string) {},
		PersistentPostRun: func(*cobra.Command, []string) {},
		RunE: func(command *cobra.Command, args []string) error {
			if len(args) != 0 {
				return inspectionError(invalidInput, "unknown dependency subcommand")
			}
			return command.Help()
		},
	}
	options := &inspectOptions{global: global}
	inspect := &cobra.Command{
		Use:   InspectName + " <tool>",
		Short: "Inspect a saved provider dependency without executing it",
		Long: "Inspect docker, podman, apple-container, or kubernetes-config for a saved built-in provider. " +
			"Reads saved metadata only. Does not look up executable candidates, run tools, " +
			"check readiness, or change the provider.",
		Args: inspectArgs,
		RunE: options.run,
	}
	inspect.Flags().
		StringVar(&options.forProvider, providerFlag, "", "Inspect this saved provider instead of the default")
	inspect.Flags().Bool(JSONFlag, false, "Print one dependency report as JSON")
	inspect.SetFlagErrorFunc(func(*cobra.Command, error) error {
		return inspectionError(invalidInput, "invalid dependency inspection flags")
	})
	group.AddCommand(inspect)
	return group
}

func inspectArgs(_ *cobra.Command, args []string) error {
	if len(args) != 1 {
		return inspectionError(invalidInput, "dependency inspect requires exactly one tool")
	}
	return nil
}

func inspectionError(code clierr.Code, message string) error {
	return &clierr.CLIError{Code: code, Message: message}
}

func ResultMode(asJSON bool, resultFormat string) (string, error) {
	if asJSON {
		return output.ModeJSON, nil
	}
	return output.ResolveMode(resultFormat)
}

func (options *inspectOptions) run(command *cobra.Command, args []string) error {
	asJSON, _ := command.Flags().GetBool(JSONFlag)
	mode, err := ResultMode(asJSON, options.global.ResultFormat)
	if err != nil {
		return inspectionError(invalidInput, "invalid dependency inspection result format")
	}
	name, err := options.providerName(command.Flags().Changed(providerFlag))
	if err != nil {
		return err
	}
	if flatpak.InSandbox() {
		return inspectionError(
			policyBlocked,
			"run dependency inspection with the host CLI outside Flatpak",
		)
	}
	report, err := inspectSavedProvider(command.Context(), inspectionRequest{
		tool:         args[0],
		home:         options.global.DevsyHome,
		contextName:  options.global.Context,
		providerName: name,
	})
	if err != nil {
		return err
	}
	return writeReport(command, mode, report)
}

func (options *inspectOptions) providerName(explicit bool) (string, error) {
	if !explicit {
		return options.global.Provider, nil
	}
	if options.forProvider == "" {
		return "", inspectionError(invalidInput, "--for-provider must not be empty")
	}
	if options.global.Provider != "" && options.global.Provider != options.forProvider {
		return "", inspectionError(
			invalidInput,
			"--provider and --for-provider must name the same provider",
		)
	}
	return options.forProvider, nil
}

func writeReport(command *cobra.Command, mode string, report dependencies.Report) error {
	out := command.OutOrStdout()
	var err error
	if mode == output.ModeJSON {
		err = json.NewEncoder(out).Encode(report)
	} else {
		_, err = fmt.Fprintf(
			out,
			"%s: %s; compatibility: %s; reachability: %s\n%s\n",
			report.Items[0].DisplayName,
			report.Availability,
			report.Compatibility,
			report.Reachability,
			report.Message,
		)
	}
	if err != nil {
		return inspectionError(clierr.CodeUnknown, "cannot write the dependency inspection report")
	}
	return nil
}

func reportMetadata() dependencies.PassiveReportMetadata {
	return dependencies.PassiveReportMetadata{
		EvaluatedAt: time.Now(), VirtualizationCapability: "not_required",
		Redact: secrets.NewEnvironmentRedactor(os.Environ()).Redact,
	}
}
