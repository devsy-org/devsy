package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func commandGroups(parent *cobra.Command) [][]string {
	var groups [][]string
	for _, child := range parent.Commands() {
		if !child.HasSubCommands() {
			continue
		}
		if child.CommandPath() == "devsy feature info" {
			continue
		}
		groups = append(groups, []string{child.Name()})
		for _, nested := range commandGroups(child) {
			groups = append(groups, append([]string{child.Name()}, nested...))
		}
	}
	return groups
}

func runRoot(args []string) (string, error) {
	root, _ := BuildRoot()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestEveryCommandGroupRejectsUnknownSubcommands(t *testing.T) {
	t.Setenv("DEVSY_HOME", t.TempDir())
	root, _ := BuildRoot()
	groups := commandGroups(root)
	require.Greater(t, len(groups), 10)

	for _, group := range groups {
		_, err := runRoot(append(append([]string{}, group...), "no-such-command"))
		require.ErrorContains(t, err, `unknown command "no-such-command"`, group)

		out, err := runRoot(group)
		require.NoError(t, err, group)
		usage := "devsy " + strings.Join(group, " ") + " [global-flags] <subcommand>"
		assert.Contains(t, out, usage, group)
	}
}

func TestUnknownSubcommandSuggestsNearestName(t *testing.T) {
	t.Setenv("DEVSY_HOME", t.TempDir())

	for typed, want := range map[string]string{
		"lst":     "Did you mean 'devsy workspace list'?",
		"stp":     "Did you mean 'devsy workspace stop'?",
		"rebuild": "Run 'devsy workspace up <workspace> --recreate' instead.",
		"zzzzz":   "Run 'devsy workspace --help' to see its commands.",
	} {
		_, err := runRoot([]string{"workspace", typed})

		var cliErr *clierr.CLIError
		require.ErrorAs(t, err, &cliErr, typed)
		assert.Equal(t, want, cliErr.Hint, typed)
	}
}
