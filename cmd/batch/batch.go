package batch

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/devsy-org/devsy/internal/terminal"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/spf13/cobra"
)

const long = `Apply one change to many repositories.

Each repository gets its own workspace from its own devcontainer.json, runs the
change script and its tests, and ends with a diff. Nothing is pushed until
"devsy batch publish" has shown the diffs and you have confirmed them.`

const example = `- Update a dependency in two repositories and test it:

    $ devsy batch run bump-lib \
        --repo https://github.com/acme/api \
        --repo https://github.com/acme/web \
        --script ./bump.sh --test-cmd "make test"

- Review the diffs, then open pull requests and merge them once checks pass:

    $ devsy batch diff bump-lib
    $ devsy batch publish bump-lib --title "Update lib to 2.0"
    $ devsy batch follow bump-lib --wait --merge`

func NewBatchCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	batchCmd := &cobra.Command{
		Use:     "batch",
		Short:   "Apply one change to many repositories",
		Long:    long,
		Example: example,
	}
	batchCmd.AddCommand(
		newRunCmd(globalFlags),
		newStatusCmd(globalFlags),
		newDiffCmd(globalFlags),
		newPublishCmd(globalFlags),
		newFollowCmd(globalFlags),
		newDeleteCmd(globalFlags),
	)
	return batchCmd
}

type session struct {
	flags   *flags.GlobalFlags
	context string
	store   batch.Store
}

func newSession(globalFlags *flags.GlobalFlags) (*session, error) {
	devsyConfig, err := config.LoadConfig(globalFlags.Context, globalFlags.Provider)
	if err != nil {
		return nil, err
	}
	workspaces, err := provider.GetWorkspacesDir(devsyConfig.DefaultContext)
	if err != nil {
		return nil, err
	}
	root, err := filepath.Abs(filepath.Join(filepath.Dir(workspaces), "batches"))
	if err != nil {
		return nil, fmt.Errorf("find the batch directory: %w", err)
	}
	return &session{
		flags:   globalFlags,
		context: devsyConfig.DefaultContext,
		store:   batch.Store{Root: root},
	}, nil
}

func (s *session) workspaces() (batch.Workspaces, error) {
	binary, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the devsy program: %w", err)
	}
	global := []string{names.FlagValue(names.Context, s.context)}
	if s.flags.Provider != "" {
		global = append(global, names.FlagValue(names.Provider, s.flags.Provider))
	}
	return batch.CLIWorkspaces{Binary: binary, Global: global}, nil
}

func (s *session) open(name string) (*batch.Batch, func(), error) {
	unlock, err := s.store.Lock(name)
	if err != nil {
		return nil, nil, err
	}
	b, err := s.store.Load(name)
	if err != nil {
		unlock()
		return nil, nil, err
	}
	return b, unlock, nil
}

func (s *session) publisher() batch.Publisher {
	return batch.Publisher{Store: s.store, Forge: batch.GitHubCLI{}}
}

func (s *session) jsonMode() (bool, error) {
	mode, err := output.ResolveMode(s.flags.ResultFormat)
	return mode == output.ModeJSON, err
}

func printJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func (s *session) printBatch(w io.Writer, b *batch.Batch) error {
	isJSON, err := s.jsonMode()
	if err != nil {
		return err
	}
	if isJSON {
		return printJSON(w, b)
	}
	rows := make([][]string, 0, len(b.Repos))
	for _, repo := range b.Repos {
		rows = append(rows, []string{
			repo.URL, string(repo.Status), changes(repo), batch.Printable(note(s.store, b, repo)),
		})
	}
	_, err = fmt.Fprint(w, table.Render([]string{"Repository", "Status", "Changes", "Note"}, rows))
	return err
}

func changes(repo *batch.Repo) string {
	if repo.Files == 0 {
		return ""
	}
	unit := " files +"
	if repo.Files == 1 {
		unit = " file +"
	}
	return strconv.Itoa(repo.Files) + unit + strconv.Itoa(repo.Insertions) +
		" -" + strconv.Itoa(repo.Deletions)
}

func note(store batch.Store, b *batch.Batch, repo *batch.Repo) string {
	if repo.Error != "" {
		first, _, _ := strings.Cut(repo.Error, "\n")
		return first + " (log: " + store.LogPath(b.Name, repo) + ")"
	}
	if repo.PullRequest != nil && repo.PullRequest.URL != "" {
		return repo.PullRequest.URL
	}
	if repo.PullRequest != nil {
		return "pushed " + repo.PullRequest.Branch
	}
	return repo.Warning
}

type prompter struct {
	all   bool
	input *bufio.Reader
}

func newPrompter(all bool) *prompter {
	return &prompter{all: all, input: bufio.NewReader(os.Stdin)}
}

func (p *prompter) confirm(ctx context.Context, question string) (bool, error) {
	if p.all {
		return true, nil
	}
	if !terminal.IsTerminalIn {
		return false, fmt.Errorf("confirmation is needed: run in a terminal, or pass %s "+
			"after reviewing the changes", names.Flag(names.Yes))
	}
	_, _ = fmt.Fprintf(os.Stderr, "%s [y/N/a(ll)/q(uit)] ", question)
	answer, err := p.readLine(ctx)
	if err != nil {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true, nil
	case "a", "all":
		p.all = true
		return true, nil
	case "q", "quit":
		return false, context.Canceled
	default:
		return false, nil
	}
}

func (p *prompter) readLine(ctx context.Context) (string, error) {
	type result struct {
		line string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		line, err := p.input.ReadString('\n')
		done <- result{line: line, err: err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case got := <-done:
		if got.err != nil && got.line == "" {
			return "", fmt.Errorf("read the answer: %w", got.err)
		}
		return got.line, nil
	}
}
