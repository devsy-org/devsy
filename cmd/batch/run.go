package batch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/batch"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/spf13/cobra"
)

type runCmd struct {
	global     *flags.GlobalFlags
	options    batch.Options
	repos      []string
	reposFile  string
	scriptFile string
	command    string
	keepFailed bool
}

func newRunCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &runCmd{global: globalFlags}
	cobraCommand := &cobra.Command{
		Use:   "run <batch-name>",
		Short: "Start a batch, or resume one",
		Long: `Start a batch, or resume one.

To start, give the repositories and either --script or --run-cmd. To resume,
give only the name: repositories that failed or did not finish run again.

A repository file has one repository a line, as URL[@branch] or a local path,
optionally followed by " -- " and that repository's test command.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return cmd.run(c, args[0])
		},
	}
	cmd.registerInputFlags(cobraCommand)
	cmd.registerWorkspaceFlags(cobraCommand)
	return cobraCommand
}

func (cmd *runCmd) registerInputFlags(c *cobra.Command) {
	cliflags.Add(c,
		cliflags.StringArray(&cmd.repos, names.Repo, nil,
			"Repository URL[@branch] or local path (repeatable)"),
		cliflags.String(&cmd.reposFile, names.ReposFile, "", "File listing repositories"),
		cliflags.String(&cmd.scriptFile, names.Script, "",
			"Script that makes the change, run inside each workspace"),
		cliflags.String(&cmd.command, names.RunCmd, "",
			"Shell command that makes the change (instead of --script)"),
		cliflags.String(&cmd.options.TestCommand, names.TestCmd, "",
			"Shell command that tests the change"),
		cliflags.Int(&cmd.options.Parallel, names.Parallel, batch.DefaultParallel,
			"Repositories to run at once (1-16)"),
		cliflags.Duration(&cmd.options.Timeout, names.Timeout, batch.DefaultTimeout,
			"Time limit for each repository"),
		cliflags.Bool(&cmd.keepFailed, names.KeepFailed, false,
			"Keep the workspace of a repository that failed, for debugging"),
	)
}

func (cmd *runCmd) registerWorkspaceFlags(c *cobra.Command) {
	cliflags.Add(c,
		cliflags.Bool(&cmd.options.Trusted, names.TrustRepositories, false,
			"Let the repositories use this machine: host commands, mounts and your credentials"),
		cliflags.StringArray(&cmd.options.PassEnv, names.PassEnv, nil,
			"Host environment variable the change and tests receive; its value is not saved"),
		cliflags.StringArray(&cmd.options.Secrets, names.Secret, nil,
			"Secret to inject when the workspace starts (see 'devsy workspace up')"),
		cliflags.StringArray(&cmd.options.Env, names.Env, nil,
			"Stored Devsy env var to inject as NAME[=TARGET]"),
		cliflags.String(&cmd.options.Devcontainer, names.DevContainer, "",
			"Devcontainer config source, as for 'devsy workspace up'"),
		cliflags.String(&cmd.options.MachineProfile, names.MachineProfile, "",
			"Machine profile for each workspace"),
		cliflags.StringArray(&cmd.options.ProviderOptions, names.ProviderOption, nil,
			"Provider option in the form KEY=VALUE"),
	)
}

var resumeFlags = []string{names.Parallel, names.Timeout, names.KeepFailed}

func (cmd *runCmd) run(c *cobra.Command, name string) error {
	s, err := newSession(cmd.global)
	if err != nil {
		return err
	}
	if _, err := s.jsonMode(); err != nil {
		return err
	}
	unlock, err := s.store.Lock(name)
	if err != nil {
		return err
	}
	defer unlock()

	b, err := cmd.load(c, s, name)
	if err != nil {
		return err
	}
	workspaces, err := s.workspaces()
	if err != nil {
		return err
	}
	ctx, cancel := up.WithSignals(c.Context())
	defer cancel()
	return cmd.execute(ctx, s, b, workspaces)
}

func (cmd *runCmd) execute(
	ctx context.Context, s *session, b *batch.Batch, workspaces batch.Workspaces,
) error {
	runner := &batch.Runner{
		Store:      s.store,
		Workspaces: workspaces,
		KeepFailed: cmd.keepFailed,
		Progress: func(repo batch.Repo, step string) {
			_, _ = fmt.Fprintf(os.Stderr, "%s: %s\n", repo.URL, step)
		},
	}
	runErr := runner.Run(ctx, b)
	if err := s.printBatch(os.Stdout, b); err != nil {
		return errors.Join(runErr, err)
	}
	if runErr != nil {
		return runErr
	}
	if failed := b.Failed(); failed > 0 {
		return fmt.Errorf("%d of %d repositories did not succeed", failed, len(b.Repos))
	}
	return nil
}

func (cmd *runCmd) load(c *cobra.Command, s *session, name string) (*batch.Batch, error) {
	existing, err := s.store.Load(name)
	switch {
	case errors.Is(err, batch.ErrNotFound):
		return cmd.create(name)
	case err != nil:
		return nil, err
	}
	return existing, cmd.override(c, existing)
}

func (cmd *runCmd) override(c *cobra.Command, b *batch.Batch) error {
	var changed []string
	for _, name := range []string{
		names.Repo, names.ReposFile, names.Script, names.RunCmd, names.TestCmd, names.PassEnv,
		names.TrustRepositories,
		names.Secret, names.Env, names.DevContainer, names.MachineProfile, names.ProviderOption,
	} {
		if c.Flags().Changed(name) {
			changed = append(changed, names.Flag(name))
		}
	}
	if len(changed) > 0 {
		return fmt.Errorf("batch %s already exists: resume it without %v, "+
			"or delete it with 'devsy batch delete %s'", b.Name, changed, b.Name)
	}
	for _, name := range resumeFlags {
		if c.Flags().Changed(name) {
			cmd.apply(name, b)
		}
	}
	return nil
}

func (cmd *runCmd) apply(name string, b *batch.Batch) {
	switch name {
	case names.Parallel:
		b.Options.Parallel = min(max(cmd.options.Parallel, 1), batch.MaxParallel)
	case names.Timeout:
		b.Options.Timeout = max(cmd.options.Timeout, time.Second)
	}
}

func (cmd *runCmd) create(name string) (*batch.Batch, error) {
	specs, err := cmd.specs()
	if err != nil {
		return nil, err
	}
	options := cmd.options
	switch {
	case cmd.scriptFile != "" && cmd.command != "":
		return nil, fmt.Errorf("give %s or %s, not both",
			names.Flag(names.Script), names.Flag(names.RunCmd))
	case cmd.scriptFile != "":
		data, err := os.ReadFile(cmd.scriptFile)
		if err != nil {
			return nil, fmt.Errorf("read the change script: %w", err)
		}
		options.Script = string(data)
	default:
		options.Script = cmd.command
	}
	return batch.New(name, options, specs)
}

func (cmd *runCmd) specs() ([]batch.RepoSpec, error) {
	var specs []batch.RepoSpec
	for _, value := range cmd.repos {
		spec, err := batch.ParseRepo(value)
		if err != nil {
			return nil, err
		}
		specs = append(specs, spec)
	}
	if cmd.reposFile == "" {
		return specs, nil
	}
	file, err := os.Open(cmd.reposFile)
	if err != nil {
		return nil, fmt.Errorf("open the repository list: %w", err)
	}
	defer func() { _ = file.Close() }()
	listed, err := batch.ParseReposFile(file)
	return append(specs, listed...), err
}
