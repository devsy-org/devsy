package compare

import (
	"strings"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/compare"
	"github.com/stretchr/testify/require"
)

func TestCheckRejectsChangedAndInvalidReviewTrees(t *testing.T) {
	current := strings.Repeat("a", 40)
	for _, tree := range []string{"", strings.Repeat("b", 40), strings.Repeat("a", 41), strings.Repeat("G", 64), current} {
		t.Run(tree, func(t *testing.T) {
			saved(
				t,
				&compare.Candidate{
					ID:      "one",
					Tree:    current,
					Unsaved: tree == current,
					State:   compare.StateChanged,
				},
			)
			cmd := newCheckCmd(&flags.GlobalFlags{Provider: "docker", ResultFormat: "json"})
			cmd.SetArgs(
				[]string{savedComparisonName, "one", "--test-cmd=true", "--require-tree=" + tree},
			)
			require.ErrorContains(t, cmd.ExecuteContext(t.Context()), "tree")
		})
	}
}
