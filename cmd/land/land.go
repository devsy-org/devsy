package land

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/batch"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/land"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/spf13/cobra"
)

const long = `Add a finished piece of work to a shared branch, if the project's checks pass with it (experimental).

Several agents, or people, work on one project at once, each on a branch of
their own. When one finishes, it hands its result in here. Devsy merges the
result onto the shared branch in a clean copy, runs the project's checks on
that copy in a workspace, and moves the shared branch only if they pass. One
result is handled at a time, so the shared branch always passes its checks.

When a result is not added, the answer says why in a form an agent can act on:
which files collided and whose work got there first, or which check fails
only once the result joins the others, with a description of what was added
since the result was started.

The checks are the "test" command and the "checks" of .devsy/delivery.json as
they are on the shared branch, or the ones given with --check. A result may
not change .devsy/ unless --allow-check-changes is set.

The shared branch is only ever moved forward to a merge that contains its
previous commit, and only if nobody moved it in the meantime. It must not be
checked out in any working folder.

Exit status: 0 added, 2 sent back (conflict or fails_combined), 3 refused or
checks_unstable.`

const example = `- A worker hands in its branch:

    $ devsy branch merge work/discount --into team/checkout \
        --task discount --goal "Total after a percentage discount"

- Start the shared branch from main with the first result:

    $ devsy branch merge work/price --into team/checkout --from main --task price

- Several results at once, checked together and apart only if that fails:

    $ devsy branch merge --into team/checkout --results-file results.json --result-format json`

type landCmd struct {
	global  *flags.GlobalFlags
	request land.Request
	source  string
	checks  []string
	file    string
	json    bool
}

func NewMergeCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &landCmd{global: globalFlags}
	cobraCommand := &cobra.Command{
		Use:     "merge [branch]",
		Short:   "Merge a branch into a shared branch if the checks pass with it (experimental)",
		Long:    long,
		Example: example,
		Args:    cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if err := cmd.pick(args); err != nil {
				return err
			}
			return cmd.run(c.Context())
		},
	}
	cmd.registerResultFlags(cobraCommand)
	cmd.registerCheckFlags(cobraCommand)
	return cobraCommand
}

func (cmd *landCmd) registerResultFlags(c *cobra.Command) {
	cliflags.Add(
		c,
		cliflags.String(
			&cmd.source,
			names.Source,
			".",
			"The git repository, or any working folder of it",
		),
		cliflags.String(&cmd.request.Onto, names.Into, "", "The shared branch"),
		cliflags.String(&cmd.request.Task, names.Task, "",
			"Name of the piece of work, shown to others whose results meet it"),
		cliflags.String(&cmd.request.Goal, names.Goal, "",
			"What the work was for, shown to others whose results meet it"),
		cliflags.String(&cmd.request.From, names.From, "",
			"Commit to start the shared branch from when it does not exist"),
		cliflags.String(&cmd.file, names.ResultsFile, "",
			`File with several results as JSON [{"result","task","goal"}], checked together`),
		cliflags.Duration(&cmd.request.Wait, names.Wait, 10*time.Minute,
			"How long to wait for another result that is being added"),
		cliflags.Duration(&cmd.request.Turn, names.Turn, 10*time.Minute,
			"How long a named task that was sent back keeps the next turn; 0 turns this off"),
	)
}

func (cmd *landCmd) registerCheckFlags(c *cobra.Command) {
	cliflags.Add(
		c,
		cliflags.StringArray(
			&cmd.checks,
			names.Check,
			nil,
			"Check as name=command (repeatable); default: those of .devsy/delivery.json on the shared branch",
		),
		cliflags.Duration(
			&cmd.request.Timeout,
			names.Timeout,
			10*time.Minute,
			"Time limit for one check",
		),
		cliflags.Bool(&cmd.request.AllowContract, names.AllowCheckChanges, false,
			"Accept a result that changes .devsy/"),
		cliflags.Bool(&cmd.request.Trust, names.TrustRepository, false,
			"Let the repository use this machine: host commands, mounts and your credentials"),
		cliflags.Bool(
			&cmd.request.Fresh,
			names.FreshWorkspace,
			false,
			"Build a new workspace for this call and remove it afterwards, instead of keeping one per shared branch",
		),
		cliflags.Bool(&cmd.request.Remove, names.RemoveWorkspace, false,
			"Remove the workspace kept for this shared branch and add nothing"),
	)
}

func (cmd *landCmd) pick(args []string) error {
	cmd.request.Result = "HEAD"
	if len(args) == 0 {
		return nil
	}
	if cmd.file != "" {
		return fmt.Errorf("give a branch or --%s, not both", names.ResultsFile)
	}
	cmd.request.Result = args[0]
	return nil
}

func (cmd *landCmd) workspaces() (batch.Workspaces, error) {
	devsyConfig, err := config.LoadConfig(cmd.global.Context, cmd.global.Provider)
	if err != nil {
		return nil, err
	}
	binary, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the devsy program: %w", err)
	}
	global := []string{names.FlagValue(names.Context, devsyConfig.DefaultContext)}
	if cmd.global.Provider != "" {
		global = append(global, names.FlagValue(names.Provider, cmd.global.Provider))
	}
	return batch.CLIWorkspaces{Binary: binary, Global: global}, nil
}

func (cmd *landCmd) items() ([]land.Item, error) {
	if cmd.file == "" {
		return []land.Item{
			{Result: cmd.request.Result, Task: cmd.request.Task, Goal: cmd.request.Goal},
		}, nil
	}
	raw, err := os.ReadFile(cmd.file)
	if err != nil {
		return nil, err
	}
	var items []land.Item
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("read %s: %w", cmd.file, err)
	}
	return items, nil
}

func (cmd *landCmd) prepare() ([]land.Item, error) {
	if cmd.request.Onto == "" {
		return nil, errors.New("name the shared branch with --" + names.Into)
	}
	mode, err := output.ResolveMode(cmd.global.ResultFormat)
	if err != nil {
		return nil, err
	}
	cmd.json = mode == output.ModeJSON
	cmd.request.Repo = cmd.source
	if cmd.request.Checks, err = land.ParseChecks(cmd.checks); err != nil {
		return nil, err
	}
	if cmd.request.Workspaces, err = cmd.workspaces(); err != nil {
		return nil, err
	}
	return cmd.items()
}

func (cmd *landCmd) run(ctx context.Context) error {
	items, err := cmd.prepare()
	if err != nil {
		return err
	}
	records, err := land.AddMany(ctx, cmd.request, items)
	if err != nil {
		if len(records) > 0 {
			return errors.Join(cmd.print(records), err)
		}
		return err
	}
	code := 0
	for _, record := range records {
		code = max(code, land.ExitCode(record.Outcome))
	}
	if err := cmd.print(records); err != nil {
		return err
	}
	if code != 0 {
		os.Exit(code)
	}
	return nil
}

func (cmd *landCmd) print(records []land.Record) error {
	if !cmd.json {
		var text strings.Builder
		for _, record := range records {
			if len(records) > 1 {
				text.WriteString(record.Task + ": ")
			}
			describe(&text, record)
		}
		_, err := fmt.Fprint(os.Stdout, text.String())
		return err
	}
	var value any = records
	if cmd.file == "" {
		value = records[0]
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(os.Stdout, string(raw))
	return err
}

func describe(text *strings.Builder, record land.Record) {
	switch record.Outcome {
	case land.Added:
		fmt.Fprintf(text, "Added to %s, which is now %.8s.\n", record.Onto, record.Tip)
	case land.AlreadyAdded:
		fmt.Fprintf(text, "%s already holds this result.\n", record.Onto)
	default:
		fmt.Fprintf(text, "Not added (%s): %s\n", record.Outcome, record.Reason)
	}
	if record.Output != "" {
		text.WriteString(record.Output + "\n")
	}
	for _, landing := range record.Since {
		fmt.Fprintf(text, "Added since your base: %s (%s) changed %s\n",
			landing.Task, landing.Goal, strings.Join(landing.Files, ", "))
	}
	if record.Advice != "" {
		text.WriteString(record.Advice + "\n")
	}
}
