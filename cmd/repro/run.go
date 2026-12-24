package repro

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	workspacecmd "github.com/devsy-org/devsy/cmd/workspace"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/repro"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/setup"
	"github.com/devsy-org/devsy/pkg/id"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/random"
	"github.com/devsy-org/devsy/pkg/secrets"
	"github.com/devsy-org/devsy/pkg/status"
	"github.com/devsy-org/devsy/pkg/version"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
)

const teardownTimeout = 2 * time.Minute

func (cmd *ReproCmd) execute(
	ctx context.Context,
	recipe repro.Recipe,
	stdout io.Writer,
) (err error) {
	ctx, cancel := up.WithSignals(ctx)
	defer cancel()

	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}
	withholdCredentials(devsyConfig)

	source, discard, err := cmd.checkoutDirectory(recipe.Repository)
	if err != nil {
		return err
	}
	defer discard()

	record := repro.Record{StartedAt: time.Now(), Recipe: recipe}
	log.Infof("cloning %s", repro.Scrub(recipe.Repository))
	if record.Commit, err = repro.Checkout(ctx, recipe.Repository, recipe.Ref, source); err != nil {
		return cancelled(ctx, err)
	}
	devContainerPath, err := cmd.prepareSource(source, recipe)
	if err != nil {
		return err
	}

	workspaceClient, cleanupSSH, err := cmd.createWorkspace(
		ctx,
		devsyConfig,
		source,
		devContainerPath,
	)
	if err != nil {
		return err
	}
	defer func() {
		defer cleanupSSH()
		if cmd.Keep {
			log.Infof("workspace %s kept", workspaceClient.Workspace())
			return
		}
		err = errors.Join(err, deleteWorkspace(workspaceClient))
	}()

	result, err := cmd.start(ctx, devsyConfig, workspaceClient, devContainerPath)
	if err != nil {
		return cancelled(ctx, err)
	}
	record.Environment = describe(ctx,
		cmd.executor(workspaceClient, devsyConfig, nil), result, workspaceClient)
	execute := cmd.executor(workspaceClient, devsyConfig, recipe.Env)
	return cmd.runSteps(ctx, execute, &record, stdout)
}

func (cmd *ReproCmd) runSteps(
	ctx context.Context,
	execute executeFunc,
	record *repro.Record,
	stdout io.Writer,
) error {
	runner := repro.Runner{Exec: execute, NewOutput: newOutput, StepTimeout: cmd.StepTimeout}
	if err := runner.Run(ctx, record); err != nil {
		return cancelled(ctx, err)
	}
	if err := cmd.writeRecord(*record, stdout); err != nil {
		return err
	}
	return exitFor(record.Verdict)
}

func (cmd *ReproCmd) checkoutDirectory(
	repository string,
) (source string, discard func(), err error) {
	directory, err := os.MkdirTemp("", "devsy-repro-")
	if err != nil {
		return "", nil, fmt.Errorf("create checkout directory: %w", err)
	}
	source = filepath.Join(directory, repositoryName(repository))
	discard = func() {
		if cmd.Keep {
			log.Infof("checkout kept at %s", source)
			return
		}
		if err := os.RemoveAll(directory); err != nil {
			log.Warnf("remove checkout %s: %v", directory, err)
		}
	}
	if err := errors.Join(
		os.Mkdir(source, 0o755),    //nolint:gosec // bind mounted for any user
		os.Chmod(directory, 0o755), //nolint:gosec // bind mounted for any user
	); err != nil {
		discard()
		return "", nil, fmt.Errorf("create checkout directory: %w", err)
	}
	return source, discard, nil
}

func (cmd *ReproCmd) prepareSource(source string, recipe repro.Recipe) (string, error) {
	devContainerPath, err := chooseConfig(source, recipe.DevContainer)
	if err != nil || cmd.TrustRepository {
		return devContainerPath, err
	}
	_, found, err := secrets.LoadProjectConfigFromRootWithOptions(source, devContainerPath, "")
	if err != nil {
		return "", err
	}
	if found {
		return "", errors.New("the repository asks for secrets from your machine, " +
			"pass --trust-repository to allow it")
	}
	return devContainerPath, nil
}

func withholdCredentials(devsyConfig *config.Config) {
	current := devsyConfig.Current()
	if current.Options == nil {
		current.Options = map[string]config.OptionValue{}
	}
	for _, option := range []string{
		config.ContextOptionSSHAgentForwarding,
		config.ContextOptionSSHAddPrivateKeys,
		config.ContextOptionGPGAgentForwarding,
		config.ContextOptionGitSSHSignatureForwarding,
		config.ContextOptionSSHInjectDockerCredentials,
		config.ContextOptionSSHInjectGitCredentials,
		config.ContextOptionGitHubCLIForwarding,
	} {
		current.Options[option] = config.OptionValue{Value: config.BoolFalse, UserProvided: true}
	}
	for _, option := range []string{
		config.ContextOptionDotfilesURL,
		config.ContextOptionDotfilesScript,
	} {
		current.Options[option] = config.OptionValue{UserProvided: true}
	}
}

func (cmd *ReproCmd) createWorkspace(
	ctx context.Context,
	devsyConfig *config.Config,
	source, devContainerPath string,
) (client.WorkspaceClient, func(), error) {
	sshConfigPath, cleanupSSH, err := workspacecmd.NewTempSSHConfig()
	if err != nil {
		return nil, nil, err
	}
	base, err := workspace2.Resolve(ctx, devsyConfig, workspace2.ResolveParams{
		Args:             []string{source},
		DesiredID:        "repro-" + id.ToDockerImageName(strings.ToLower(random.String(8))),
		IDE:              string(config.IDENone),
		DevContainerPath: devContainerPath,
		SSHConfigPath:    sshConfigPath,
		Owner:            cmd.Owner,
	})
	if err != nil {
		cleanupSSH()
		return nil, nil, err
	}
	workspaceClient, ok := base.(client.WorkspaceClient)
	if !ok || !workspaceClient.AgentLocal() {
		err := errors.New(
			"repro needs a provider that runs containers on this machine, such as docker",
		)
		if ok {
			err = errors.Join(err, deleteWorkspace(workspaceClient))
		}
		cleanupSSH()
		return nil, nil, err
	}
	return workspaceClient, cleanupSSH, nil
}

func deleteWorkspace(workspaceClient client.BaseWorkspaceClient) error {
	ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
	defer cancel()
	if err := workspaceClient.Delete(ctx, client.DeleteOptions{Force: true}); err != nil {
		return fmt.Errorf("delete workspace %s: %w", workspaceClient.Workspace(), err)
	}
	return nil
}

func (cmd *ReproCmd) start(
	ctx context.Context,
	devsyConfig *config.Config,
	workspaceClient client.WorkspaceClient,
	devContainerPath string,
) (*devcconfig.Result, error) {
	reporter, err := status.NewCLIReporter(status.CLIOptions{
		Format:   "plain",
		Out:      os.Stderr,
		Prefix:   "repro",
		Verbose:  log.InfoEnabled(),
		Pipeline: status.PipelineWorkspaceUp,
		Envelope: func(status.Event) error { return nil },
	})
	if err != nil {
		return nil, err
	}
	options := provider.CLIOptions{
		RestrictHostAccess: !cmd.TrustRepository,
		DevContainerPath:   devContainerPath,
		WaitFor:            string(setup.PhasePostCreate),
	}
	result, err := up.RunHeadless(ctx, workspaceClient, up.HeadlessOptions{
		GlobalFlags: cmd.GlobalFlags,
		DevsyConfig: devsyConfig,
		CLIOptions:  options,
		Reporter:    reporter,
	})
	if err != nil {
		return nil, fmt.Errorf("start devcontainer: %w", err)
	}
	return result, nil
}

type executeFunc = func(context.Context, string, time.Duration, io.Writer) (repro.Execution, error)

func (cmd *ReproCmd) executor(
	workspaceClient client.BaseWorkspaceClient,
	devsyConfig *config.Config,
	env map[string]string,
) executeFunc {
	return func(
		ctx context.Context,
		command string,
		timeout time.Duration,
		out io.Writer,
	) (repro.Execution, error) {
		result, err := workspace2.ExecOneShot(ctx, workspace2.ExecOneShotOptions{
			WorkspaceName:  workspaceClient.Workspace(),
			Command:        []string{"sh", "-c", command},
			Env:            env,
			TimeoutSeconds: max(1, int(timeout.Seconds())),
			Owner:          cmd.Owner,
			Context:        devsyConfig.DefaultContext,
			Stdout:         out,
			Stderr:         out,
		})
		if err != nil {
			return repro.Execution{}, fmt.Errorf("run step in workspace: %w", err)
		}
		return repro.Execution{
			ExitCode: result.ExitCode,
			Duration: time.Duration(result.DurationMS) * time.Millisecond,
			TimedOut: result.TimedOut,
		}, nil
	}
}

const describeScript = `. /etc/os-release 2>/dev/null && echo "OS=$PRETTY_NAME"
echo "Architecture=$(uname -m)"
echo "Kernel=$(uname -r)"
for tool in git gcc node npm python3 go java ruby cargo dotnet php; do
  command -v "$tool" >/dev/null 2>&1 || continue
  case "$tool" in
    go) printf '%s=%s\n' "$tool" "$(go version 2>&1 | head -n 1)" ;;
    java) printf '%s=%s\n' "$tool" "$(java -version 2>&1 | head -n 1)" ;;
    *) printf '%s=%s\n' "$tool" "$("$tool" --version 2>&1 | head -n 1)" ;;
  esac
done`

func describe(
	ctx context.Context,
	execute executeFunc,
	result *devcconfig.Result,
	workspaceClient client.WorkspaceClient,
) repro.Environment {
	environment := repro.Environment{
		DevsyVersion: version.GetVersion(),
		Provider:     workspaceClient.Provider(),
		Details:      toolVersions(ctx, execute),
	}
	if result == nil {
		return environment
	}
	if result.MergedConfig != nil {
		environment.Image = result.MergedConfig.Image
	}
	if result.ContainerDetails != nil {
		environment.ImageDigest = imageDigest(ctx, workspaceClient, result.ContainerDetails.ID)
	}
	return environment
}

func imageDigest(
	ctx context.Context,
	workspaceClient client.WorkspaceClient,
	container string,
) string {
	docker := workspace2.ResolveDockerCommand(workspaceClient.WorkspaceConfig(), "")
	digest, err := exec.CommandContext( //nolint:gosec // provider's container CLI
		ctx, docker, "inspect", "--format", "{{.Image}}", container,
	).Output()
	if err != nil {
		log.Debugf("read image digest: %v", err)
	}
	return strings.TrimSpace(string(digest))
}

func toolVersions(ctx context.Context, execute executeFunc) map[string]string {
	versions := map[string]string{}
	out := newOutput()
	if _, err := execute(ctx, describeScript, time.Minute, out); err != nil {
		log.Warnf("read tool versions: %v", err)
		return versions
	}
	for line := range strings.Lines(out.String()) {
		if name, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			versions[name] = value
		}
	}
	return versions
}
