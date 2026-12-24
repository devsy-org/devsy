package workspace

import (
	"testing"

	"github.com/devsy-org/devsy/pkg/provider"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/stretchr/testify/assert"
)

func TestExpiryActionDeletesOnlyWhenAskedTo(t *testing.T) {
	const stop, remove = workspace2.OnExpiryStop, workspace2.OnExpiryDelete
	for name, test := range map[string]struct {
		workspace provider.Workspace
		want      string
	}{
		"unset":    {provider.Workspace{}, stop},
		"stop":     {provider.Workspace{OnExpiry: stop}, stop},
		"unknown":  {provider.Workspace{OnExpiry: "Delete"}, stop},
		"delete":   {provider.Workspace{OnExpiry: remove}, remove},
		"imported": {provider.Workspace{OnExpiry: remove, Imported: true}, stop},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, test.want, workspace2.ExpiryAction(&test.workspace))
		})
	}
}

func TestPruneOptionsSelectWorkspaces(t *testing.T) {
	assert.True(t, PruneOptions{}.selects("a"))
	assert.True(t, PruneOptions{Workspaces: []string{"a"}}.selects("a"))
	assert.False(t, PruneOptions{Workspaces: []string{"a"}}.selects("b"))
}
