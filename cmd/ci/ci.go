package ci

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	workspacecmd "github.com/devsy-org/devsy/cmd/workspace"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/devcontainer/setup"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/trust"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

const (
	teardownTimeout = 2 * time.Minute
	runCmdFlag      = "run-cmd"
	keepFlag        = "keep"
)

// CICmd holds the ci command flags.
type CICmd struct {
	*flags.GlobalFlags
	provider.CLIOptions

	ProviderOptions    []string
	RunCmd             []string
	RunCmdString       string
	RemoteEnv          []string
	Keep               bool
	Machine            string
	SecretsFile        string
	FeatureSecretsFile string
}

// NewCICmd creates a new ci command.
func NewCICmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &CICmd{GlobalFlags: flags}
	ciCmd := &cobra.Command{
		Use:   "ci [flags] [workspace-path|workspace-name] -- <cmd> [args...]",
		Short: "Build a devcontainer, run a command inside it, then tear it down",
		Long: `Build a devcontainer, run a command inside it, then tear it down.

The workspace is deleted afterwards. A non-zero exit from the command is
returned as the exit code of "devsy ci".`,
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			source, runCmd, err := splitArgs(cobraCmd, args, cmd.RunCmdString)
			if err != nil {
				return err
			}
			cmd.RunCmd = runCmd
			return cmd.execute(cobraCmd.Context(), source)
		},
	}

	cmd.registerFlags(ciCmd)
	return ciCmd
}

func (cmd *CICmd) registerFlags(ciCmd *cobra.Command) {
	cmd.registerRunFlags(ciCmd)
	cmd.registerBuildFlags(ciCmd)
	cmd.registerWorkspaceFlags(ciCmd)
	cmd.registerSecretsFlags(ciCmd)
}

func (cmd *CICmd) registerRunFlags(ciCmd *cobra.Command) {
	cliflags.Add(ciCmd,
		cliflags.String(&cmd.RunCmdString, runCmdFlag, "",
			"Shell command to run inside the container, executed via sh -c "+
				"(alternative to specifying an argv after --)"),
		cliflags.StringSlice(&cmd.RemoteEnv, names.RemoteEnv, nil,
			"Environment variables to set in the container at run time (KEY=VALUE, repeatable)"),
		cliflags.Bool(&cmd.Keep, keepFlag, false,
			"Keep the workspace after running instead of tearing it down (useful for debugging)"),
	)
}

func (cmd *CICmd) registerBuildFlags(ciCmd *cobra.Command) {
	cliflags.Add(ciCmd,
		cliflags.String(&cmd.DevContainerSource, names.DevContainer, "",
			"Select the devcontainer config source, overriding project discovery: "+
				`"none" (ignore the project config), "image:<ref>" (use only that image), `+
				`"id:<name>" (a named .devcontainer/<name> profile), or a path to a devcontainer.json`),
		cliflags.Bool(&cmd.NoCache, names.NoCache, false,
			"Do not use the build cache when building the image"),
		cliflags.String(&cmd.RunPlatform, names.Platform, "",
			"Run the container under a specific platform via emulation (e.g. linux/amd64)"),
		cliflags.Value(&cmd.GitCloneStrategy, names.GitCloneStrategy,
			"The git clone strategy Devsy uses to checkout git based workspaces "+
				"(full, blobless, treeless or shallow)"),
		cliflags.Bool(&cmd.GitCloneRecursiveSubmodules, names.GitRecurseSubmodules, false,
			"Clone submodules recursively"),
		cliflags.StringArray(&cmd.CacheFrom, names.CacheFrom, nil,
			"Cache sources for the build (e.g., myregistry.io/cache:latest). "+
				"Reuse a pre-built image to warm the build"),
	)
	cliflags.RegisterDevContainerModifierFlags(ciCmd.Flags(), cliflags.DevContainerModifierFlags{
		Features: &cmd.AdditionalFeatures,
	})
}

func (cmd *CICmd) registerWorkspaceFlags(ciCmd *cobra.Command) {
	cliflags.Add(ciCmd,
		cliflags.StringSlice(&cmd.ProviderOptions, names.ProviderOption, nil,
			"Provider option in the form KEY=VALUE"),
		cliflags.String(&cmd.Machine, names.Machine, "",
			"The machine to use for this workspace. The machine needs to exist beforehand"),
		cliflags.StringArray(&cmd.WorkspaceEnv, names.WorkspaceEnv, nil,
			"Env variables available at build/lifecycle time (KEY=VALUE, repeatable)"),
		cliflags.StringSlice(&cmd.WorkspaceEnvFile, names.WorkspaceEnvFile, nil,
			"Path to files containing a list of extra env variables to put into the workspace"),
		cliflags.StringArray(
			&cmd.InitEnv,
			names.InitEnv,
			nil,
			"Extra env variables to inject during workspace initialization (KEY=VALUE, repeatable)",
		),
	)
}

func (cmd *CICmd) registerSecretsFlags(ciCmd *cobra.Command) {
	cliflags.Add(ciCmd,
		cliflags.String(
			&cmd.SecretsFile,
			names.SecretsFile,
			"",
			`JSON file ({"KEY":"value"}) of secrets injected into lifecycle commands`,
		),
		cliflags.String(&cmd.FeatureSecretsFile, names.FeatureSecretsFile, "",
			"Path to a JSON file containing secret values for features, format: "+
				`{"featureId": {"optionName": "value"}}`),
		cliflags.StringArray(
			&cmd.Secrets,
			names.Secret,
			nil,
			"Secret to inject: NAME or source-qualified TYPE:SOURCE/NAME[,type=env|mount][,target=X]; "+
				"type=env (default) sets an env var, type=mount writes /run/secrets/<target>. Repeatable",
		),
		cliflags.StringArray(&cmd.EnvVars, names.Env, nil,
			"Stored Devsy env var to inject into the workspace as NAME[=TARGET]. Repeatable"),
		cliflags.StringArray(&cmd.BuildSecretNames, names.BuildSecret, nil,
			"Secret to expose to the build via BuildKit; accepts NAME or TYPE:SOURCE/NAME "+
				"(RUN --mount=type=secret,id=NAME). Repeatable"),
		cliflags.String(&cmd.GitTokenSecret, names.GitToken, "",
			"Secret holding an access token for cloning a private HTTP repository; "+
				"accepts NAME or TYPE:SOURCE/NAME; repository-owned sources cannot bootstrap their own clone"),
		cliflags.String(&cmd.GitTokenUsername, names.GitTokenUsername, "",
			"Username for --git-token (default inferred from the repo host)"),
	)
}

func splitArgs(
	cobraCmd *cobra.Command, args []string, runCmdString string,
) (string, []string, error) {
	dash := cobraCmd.ArgsLenAtDash()

	var sourceArgs, cmdArgs []string
	if dash >= 0 {
		sourceArgs = args[:dash]
		cmdArgs = args[dash:]
	} else {
		sourceArgs = args
	}

	if len(sourceArgs) > 1 {
		return "", nil, fmt.Errorf("expected at most one workspace source, got %d", len(sourceArgs))
	}

	if len(cmdArgs) == 0 {
		if runCmdString != "" {
			cmdArgs = []string{"sh", "-c", runCmdString}
		}
	} else if runCmdString != "" {
		return "", nil, fmt.Errorf("specify the command after -- or via --run-cmd, not both")
	}
	if len(cmdArgs) == 0 {
		return "", nil, fmt.Errorf("a command to run is required after -- or via --run-cmd")
	}

	source := ""
	if len(sourceArgs) == 1 {
		source = sourceArgs[0]
	}
	return source, cmdArgs, nil
}

func (cmd *CICmd) execute(ctx context.Context, source string) (err error) {
	if err := cmd.validateEnv(); err != nil {
		return err
	}
	if err := devcontainer.ResolveSourceSpec(&cmd.CLIOptions); err != nil {
		return err
	}

	// Convert SIGINT/SIGTERM (e.g. a cancelled CI job) into context
	// cancellation so the deferred teardown still runs instead of leaking the
	// workspace.
	ctx, cancel := up.WithSignals(ctx)
	defer cancel()
	// Progress goes to stderr and the command's own output is the result, so the
	// format only needs to be valid.
	if _, err := output.ResolveMode(cmd.ResultFormat); err != nil {
		return err
	}
	reporter, err := newStatusReporter(os.Stderr, log.InfoEnabled(), cmd.NoStatus)
	if err != nil {
		return err
	}

	devsyConfig, cfgErr := cmd.loadConfig()
	if cfgErr != nil {
		return cfgErr
	}

	resolved, resolveErr := cmd.resolveWorkspace(ctx, devsyConfig, source)
	if resolveErr != nil {
		return resolveErr
	}
	// release tears down the workspace; join error with the result.
	defer func() {
		err = errors.Join(err, resolved.release(reporter))
	}()
	workspaceClient := resolved.client

	if err := cmd.startWorkspace(ctx, devsyConfig, workspaceClient, reporter); err != nil {
		return err
	}

	log.Debugf("running command in devcontainer: %s", strings.Join(cmd.RunCmd, " "))
	return status.Run(ctx, reporter, status.Operation{
		Phase: status.PhaseRunningCommand,
		Step:  "CI command",
	}, func(ctx context.Context) error {
		return cmd.runInContainer(ctx, workspaceClient)
	})
}

func (cmd *CICmd) loadConfig() (*config.Config, error) {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return nil, err
	}
	if devsyConfig.ContextOption(config.ContextOptionSSHStrictHostKeyChecking) == config.BoolTrue {
		cmd.StrictHostKeyChecking = true
	}
	return devsyConfig, nil
}

type resolvedWorkspace struct {
	client   client.BaseWorkspaceClient
	cleanup  func() error
	teardown bool
}

func (r *resolvedWorkspace) release(reporter status.Reporter) error {
	if !r.teardown {
		return r.cleanup()
	}
	return status.Run(context.Background(), reporter, status.Operation{
		Phase: status.PhaseDeletingWorkspace,
	}, func(context.Context) error {
		return r.cleanup()
	})
}

// resolveWorkspace resolves (creating if needed) the workspace to run in.
func (cmd *CICmd) resolveWorkspace(
	ctx context.Context,
	devsyConfig *config.Config,
	source string,
) (*resolvedWorkspace, error) {
	var args []string
	if source != "" {
		args = []string{source}
	}
	exists := workspace2.Exists(
		ctx,
		devsyConfig,
		workspace2.LookupOptions{Args: args, Owner: cmd.Owner},
	)

	sshConfigPath, cleanupSSH, err := workspacecmd.NewTempSSHConfig()
	if err != nil {
		return nil, err
	}

	workspaceClient, err := workspace2.Resolve(ctx, devsyConfig, workspace2.ResolveParams{
		Args:                args,
		IDE:                 ciIDE(source, exists),
		DesiredMachine:      cmd.Machine,
		ProviderUserOptions: cmd.ProviderOptions,
		DevContainerImage:   cmd.DevContainerImage,
		DevContainerPath:    cmd.DevContainerPath,
		DevContainerID:      cmd.DevContainerID,
		DevContainerSource:  cmd.DevContainerSource,
		SSHConfigPath:       sshConfigPath,
		UID:                 cmd.UID,
		Owner:               cmd.Owner,
	})
	if err != nil {
		cleanupSSH()
		return nil, err
	}

	teardown := exists == "" && !cmd.Keep
	cleanup := func() error {
		defer cleanupSSH()
		if teardown {
			return cmd.teardown(workspaceClient)
		}
		return nil
	}
	return &resolvedWorkspace{client: workspaceClient, cleanup: cleanup, teardown: teardown}, nil
}

func ciIDE(source, existing string) string {
	if source != "" && existing == "" {
		return string(config.IDENone)
	}
	return ""
}

// runInContainer runs the command inside the started container.
func (cmd *CICmd) runInContainer(ctx context.Context, c client.BaseWorkspaceClient) error {
	execCmd := &workspacecmd.ExecCmd{
		GlobalFlags:   cmd.GlobalFlags,
		WorkspaceName: c.Workspace(),
		RemoteEnv:     cmd.RemoteEnv,
	}
	return execCmd.Run(ctx, cmd.RunCmd)
}

func (cmd *CICmd) teardown(c client.BaseWorkspaceClient) error {
	log.Debugf("tearing down workspace")
	ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
	defer cancel()
	if err := c.Delete(ctx, client.DeleteOptions{Force: true}); err != nil {
		return fmt.Errorf("delete workspace: %w", err)
	}
	return nil
}

func (cmd *CICmd) validateEnv() error {
	for _, env := range cmd.RemoteEnv {
		parts := strings.SplitN(env, "=", 2)
		if len(parts) != 2 || parts[0] == "" {
			return fmt.Errorf("invalid %s value %q: must be KEY=VALUE format",
				names.Flag(names.RemoteEnv), env)
		}
	}
	return nil
}

func (cmd *CICmd) waitForStartCommands() {
	cmd.WaitFor = string(setup.PhasePostStart)
}

func (cmd *CICmd) startWorkspace(
	ctx context.Context,
	devsyConfig *config.Config,
	workspaceClient client.BaseWorkspaceClient,
	reporter status.Reporter,
) error {
	if _, ok := workspaceClient.(client.WorkspaceClient); !ok {
		return fmt.Errorf("ci is currently not supported for proxy providers")
	}

	cmd.waitForStartCommands()
	cmd.HostTrust = trust.Granted

	if _, err := up.RunHeadless(ctx, workspaceClient, up.HeadlessOptions{
		GlobalFlags:        cmd.GlobalFlags,
		DevsyConfig:        devsyConfig,
		CLIOptions:         cmd.CLIOptions,
		Reporter:           reporter,
		ProviderOptions:    cmd.ProviderOptions,
		SecretsFile:        cmd.SecretsFile,
		FeatureSecretsFile: cmd.FeatureSecretsFile,
	}); err != nil {
		return fmt.Errorf("start devcontainer: %w", err)
	}
	return nil
}
