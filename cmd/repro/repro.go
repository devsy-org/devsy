package repro

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/clierr"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/repro"
	"github.com/devsy-org/devsy/internal/tailbuffer"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/spf13/cobra"
)

const (
	outputCap          = 32 * 1024
	defaultStepTimeout = 10 * time.Minute
)

type ReproCmd struct {
	*flags.GlobalFlags

	Repository      string
	Ref             string
	Issue           string
	DevContainer    string
	Run             []string
	ExpectExit      int
	ExpectOutput    string
	Env             []string
	Report          string
	StepTimeout     time.Duration
	Keep            bool
	TrustRepository bool

	hasExpectExit bool
}

func NewReproCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &ReproCmd{GlobalFlags: globalFlags}
	reproCmd := &cobra.Command{
		Use:   "reproduce [recipe.yaml]",
		Short: "Run the steps of a bug report in a clean dev container and record the result",
		Long: `Run the steps of a bug report in a clean dev container and record the result.

Devsy clones the repository at the given ref, builds its dev container, runs
each step and writes a record of the commands, output, exit codes and
environment. The workspace is deleted afterwards.

Host credentials are not forwarded into the workspace. A dev container
configuration that asks for access to the host is refused unless you pass
--trust-repository. This is not a sandbox for hostile code.

Exit code 0 means the bug reproduced, or the recipe had no expectation to
check. 1 means it did not reproduce. 2 means a setup step failed or a check
timed out.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			cmd.hasExpectExit = cobraCmd.Flags().Changed("expect-exit")
			recipe, err := cmd.recipe(args)
			if err != nil {
				return err
			}
			ctx, cancel := up.WithSignals(cobraCmd.Context())
			defer cancel()
			record, err := Run(ctx, cmd.options(recipe))
			if err != nil {
				return err
			}
			if err := cmd.writeRecord(record, cobraCmd.OutOrStdout()); err != nil {
				return err
			}
			return exitFor(record.Verdict)
		},
	}
	cmd.registerFlags(reproCmd)
	return reproCmd
}

func (cmd *ReproCmd) registerFlags(reproCmd *cobra.Command) {
	cliflags.Add(
		reproCmd,
		cliflags.String(&cmd.Repository, "repo", "", "Git URL of the repository"),
		cliflags.String(
			&cmd.Ref,
			"ref",
			"",
			"Branch, tag, commit or pull/<number>/head to check out",
		),
		cliflags.String(&cmd.Issue, "issue", "", "Link to the bug report, saved in the record"),
		cliflags.String(&cmd.DevContainer, names.DevContainer, "",
			"Config to use: a devcontainer.json path inside the repository, id:<name>, "+
				`image:<ref> or "none"`),
		cliflags.StringArray(&cmd.Run, "run", nil, "Shell command to run as a step (repeatable)"),
		cliflags.Int(&cmd.ExpectExit, "expect-exit", 0,
			"Exit code of the last --run step when the bug is present"),
		cliflags.String(&cmd.ExpectOutput, "expect-output", "",
			"Text the last --run step prints when the bug is present"),
		cliflags.StringArray(&cmd.Env, names.RemoteEnv, nil,
			"Environment variable for the steps (KEY=VALUE, repeatable)"),
		cliflags.String(&cmd.Report, "report", "",
			"Write the record to this file, as JSON if it ends in .json and Markdown otherwise"),
		cliflags.Duration(&cmd.StepTimeout, "step-timeout", defaultStepTimeout,
			"Time limit for a step that does not set its own"),
		cliflags.Bool(&cmd.Keep, "keep", false, "Keep the workspace and checkout afterwards"),
		cliflags.Bool(&cmd.TrustRepository, names.TrustRepository, false,
			"Allow dev container settings that reach the host, such as initializeCommand, "+
				"bind mounts and privileged mode"),
	)
}

func (cmd *ReproCmd) recipe(args []string) (repro.Recipe, error) {
	var recipe repro.Recipe
	if len(args) == 1 {
		loaded, err := repro.LoadRecipe(args[0])
		if err != nil {
			return recipe, err
		}
		recipe = loaded
	}
	override := func(target *string, value string) {
		if value != "" {
			*target = value
		}
	}
	override(&recipe.Repository, cmd.Repository)
	override(&recipe.Ref, cmd.Ref)
	override(&recipe.Issue, cmd.Issue)
	override(&recipe.DevContainer, cmd.DevContainer)
	if err := cmd.addEnv(&recipe); err != nil {
		return recipe, err
	}
	if err := cmd.addSteps(&recipe); err != nil {
		return recipe, err
	}
	return recipe, recipe.Validate()
}

func (cmd *ReproCmd) addEnv(recipe *repro.Recipe) error {
	for _, entry := range cmd.Env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			return fmt.Errorf("invalid %s value %q: must be KEY=VALUE format",
				names.Flag(names.RemoteEnv), entry)
		}
		if recipe.Env == nil {
			recipe.Env = map[string]string{}
		}
		recipe.Env[name] = value
	}
	return nil
}

func (cmd *ReproCmd) addSteps(recipe *repro.Recipe) error {
	for _, command := range cmd.Run {
		recipe.Steps = append(recipe.Steps, repro.Step{Run: command})
	}
	if !cmd.hasExpectExit && cmd.ExpectOutput == "" {
		return nil
	}
	if len(cmd.Run) == 0 {
		return errors.New("--expect-exit and --expect-output need a --run step")
	}
	last := &recipe.Steps[len(recipe.Steps)-1]
	if cmd.hasExpectExit {
		last.ExpectExit = &cmd.ExpectExit
	}
	last.ExpectOutput = cmd.ExpectOutput
	return nil
}

type lockedOutput struct {
	mu     sync.Mutex
	buffer *tailbuffer.Buffer
}

func (o *lockedOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buffer.Write(p)
}

func (o *lockedOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buffer.String()
}

func newOutput() repro.Output {
	return &lockedOutput{buffer: tailbuffer.New(outputCap)}
}

func (cmd *ReproCmd) options(recipe repro.Recipe) Options {
	return Options{
		GlobalFlags:     cmd.GlobalFlags,
		Recipe:          recipe,
		StepTimeout:     cmd.StepTimeout,
		Keep:            cmd.Keep,
		TrustRepository: cmd.TrustRepository,
	}
}

func (cmd *ReproCmd) writeRecord(record repro.Record, stdout io.Writer) error {
	var data []byte
	if strings.EqualFold(filepath.Ext(cmd.Report), ".json") {
		encoded, err := record.JSON()
		if err != nil {
			return err
		}
		data = encoded
	} else {
		markdown, err := record.Markdown()
		if err != nil {
			return err
		}
		data = []byte(markdown)
	}
	if cmd.Report == "" {
		_, err := stdout.Write(data)
		return err
	}
	if err := os.WriteFile(cmd.Report, data, 0o600); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	log.Infof("%s. Record written to %s", record.Verdict, cmd.Report)
	return nil
}

func exitFor(verdict repro.Verdict) error {
	switch verdict {
	case repro.VerdictNotReproduced:
		return &clierr.CommandExitError{Code: 1}
	case repro.VerdictIncomplete:
		return &clierr.CommandExitError{Code: 2}
	default:
		return nil
	}
}

func repositoryName(repository string) string {
	name := strings.TrimSuffix(path.Base(strings.TrimRight(repository, "/")), ".git")
	name = name[strings.LastIndex(name, ":")+1:]
	if name == "" || slices.Contains([]string{".", "..", "/"}, name) {
		return "repository"
	}
	return name
}

func subfolderConfigs(root string) ([]string, error) {
	for _, conventional := range []string{".devcontainer/devcontainer.json", ".devcontainer.json"} {
		if _, err := os.Lstat(filepath.Join(root, conventional)); err == nil {
			return nil, nil
		}
	}
	matches, err := filepath.Glob(filepath.Join(root, ".devcontainer", "*", "devcontainer.json"))
	if err != nil {
		return nil, err
	}
	found := make([]string, 0, len(matches))
	for _, match := range matches {
		relative, err := filepath.Rel(root, match)
		if err != nil {
			return nil, err
		}
		found = append(found, filepath.ToSlash(relative))
	}
	return found, nil
}

func chooseConfig(root, requested string) (string, error) {
	if requested != "" {
		return requested, checkInside(root, requested)
	}
	found, err := subfolderConfigs(root)
	if err != nil || len(found) == 0 {
		return "", err
	}
	if len(found) > 1 {
		return "", fmt.Errorf(
			"the repository has several dev containers, set --devcontainer to one of: %s",
			strings.Join(found, ", "))
	}
	return found[0], nil
}

func checkInside(root, requested string) error {
	resolved, err := filepath.EvalSymlinks(filepath.Join(root, requested))
	if err != nil {
		return fmt.Errorf("devcontainer path %q: %w", requested, err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(resolvedRoot, resolved)
	if err != nil || !filepath.IsLocal(relative) || !filepath.IsLocal(requested) {
		return fmt.Errorf("devcontainer path %q must be inside the repository", requested)
	}
	return nil
}

func cancelled(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), err)
	}
	return err
}
