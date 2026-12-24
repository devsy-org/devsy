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

	"github.com/devsy-org/devsy/cmd/flags"
	workspacecmd "github.com/devsy-org/devsy/cmd/workspace"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/repro"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer"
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

type Options struct {
	GlobalFlags     *flags.GlobalFlags
	Recipe          repro.Recipe
	StepTimeout     time.Duration
	Keep            bool
	TrustRepository bool
}

type runner struct {
	Options
	devsyConfig *config.Config
	config      provider.CLIOptions
}

func Run(ctx context.Context, options Options) (record repro.Record, err error) {
	recipe := options.Recipe
	if err := recipe.Validate(); err != nil {
		return record, err
	}
	if options.StepTimeout <= 0 {
		options.StepTimeout = defaultStepTimeout
	}
	run := &runner{Options: options}
	run.devsyConfig, err = config.LoadConfig(
		options.GlobalFlags.Context,
		options.GlobalFlags.Provider,
	)
	if err != nil {
		return record, err
	}
	withholdCredentials(run.devsyConfig)

	source, discard, err := run.checkoutDirectory(recipe.Repository)
	if err != nil {
		return record, err
	}
	defer discard()

	record = repro.Record{StartedAt: time.Now(), Recipe: recipe}
	log.Infof("cloning %s", repro.Scrub(recipe.Repository))
	if record.Commit, err = repro.Checkout(ctx, recipe.Repository, recipe.Ref, source); err != nil {
		return record, cancelled(ctx, err)
	}
	if err := run.prepareSource(source); err != nil {
		return record, err
	}

	if err := run.inWorkspace(ctx, source, &record); err != nil {
		return record, cancelled(ctx, err)
	}
	return record.Scrubbed(os.Environ()), nil
}

func (r *runner) inWorkspace(ctx context.Context, source string, record *repro.Record) (err error) {
	workspaceClient, cleanupSSH, err := r.createWorkspace(ctx, source)
	if err != nil {
		return err
	}
	defer func() {
		defer cleanupSSH()
		if r.Keep {
			log.Infof("workspace %s kept", workspaceClient.Workspace())
			return
		}
		err = errors.Join(err, deleteWorkspace(workspaceClient))
	}()
	return r.record(ctx, workspaceClient, record)
}

func (r *runner) record(
	ctx context.Context,
	workspaceClient client.WorkspaceClient,
	record *repro.Record,
) error {
	result, err := r.start(ctx, workspaceClient)
	if err != nil {
		return err
	}
	record.Environment = describe(ctx, r.executor(workspaceClient, nil), result, workspaceClient)
	steps := repro.Runner{
		Exec:        r.executor(workspaceClient, r.Recipe.Env),
		NewOutput:   newOutput,
		StepTimeout: r.StepTimeout,
	}
	return steps.Run(ctx, record)
}

func (r *runner) checkoutDirectory(
	repository string,
) (source string, discard func(), err error) {
	directory, err := os.MkdirTemp("", "devsy-repro-")
	if err != nil {
		return "", nil, fmt.Errorf("create checkout directory: %w", err)
	}
	source = filepath.Join(directory, repositoryName(repository))
	discard = func() {
		if r.Keep {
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

func (r *runner) prepareSource(source string) error {
	if err := r.chooseDevContainer(source); err != nil || r.TrustRepository {
		return err
	}
	if err := checkExtends(source, r.config.DevContainerPath); err != nil {
		return err
	}
	_, found, err := secrets.LoadProjectConfigFromRootWithOptions(
		source, r.config.DevContainerPath, r.config.DevContainerID)
	if err != nil {
		return err
	}
	if found {
		return errors.New("the repository asks for secrets from your machine, " +
			"which needs the repository to be trusted")
	}
	return nil
}

func checkExtends(source, chosen string) error {
	profiles, err := filepath.Glob(filepath.Join(source, ".devcontainer", "*", "devcontainer.json"))
	if err != nil {
		return err
	}
	candidates := []string{chosen, ".devcontainer/devcontainer.json", ".devcontainer.json"}
	for _, profile := range profiles {
		relative, err := filepath.Rel(source, profile)
		if err != nil {
			return err
		}
		candidates = append(candidates, relative)
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if err := devcconfig.CheckExtendsContained(source, candidate); err != nil {
			return err
		}
	}
	return nil
}

func (r *runner) chooseDevContainer(source string) error {
	spec, err := devcontainer.ParseSourceSpec(r.Recipe.DevContainer)
	if err != nil {
		return err
	}
	if spec == nil || spec.Kind == devcontainer.SourcePath {
		r.config.DevContainerPath, err = chooseConfig(source, r.Recipe.DevContainer)
		return err
	}
	r.config.DevContainerSource = r.Recipe.DevContainer
	return devcontainer.ResolveSourceSpec(&r.config)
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

func (r *runner) createWorkspace(
	ctx context.Context,
	source string,
) (client.WorkspaceClient, func(), error) {
	sshConfigPath, cleanupSSH, err := workspacecmd.NewTempSSHConfig()
	if err != nil {
		return nil, nil, err
	}
	base, err := workspace2.Resolve(ctx, r.devsyConfig, workspace2.ResolveParams{
		Args:               []string{source},
		DesiredID:          "repro-" + id.ToDockerImageName(strings.ToLower(random.String(8))),
		IDE:                string(config.IDENone),
		DevContainerPath:   r.config.DevContainerPath,
		DevContainerID:     r.config.DevContainerID,
		DevContainerSource: r.config.DevContainerSource,
		SSHConfigPath:      sshConfigPath,
		Owner:              r.GlobalFlags.Owner,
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

func (r *runner) start(
	ctx context.Context,
	workspaceClient client.WorkspaceClient,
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
	options := r.config
	options.RestrictHostAccess = !r.TrustRepository
	options.WaitFor = string(setup.PhasePostCreate)
	result, err := up.RunHeadless(ctx, workspaceClient, up.HeadlessOptions{
		GlobalFlags: r.GlobalFlags,
		DevsyConfig: r.devsyConfig,
		CLIOptions:  options,
		Reporter:    reporter,
	})
	if err != nil {
		return nil, fmt.Errorf("start devcontainer: %w", err)
	}
	return result, nil
}

type executeFunc = func(context.Context, string, time.Duration, io.Writer) (repro.Execution, error)

func (r *runner) executor(
	workspaceClient client.BaseWorkspaceClient,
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
			Owner:          r.GlobalFlags.Owner,
			Context:        r.devsyConfig.DefaultContext,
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
