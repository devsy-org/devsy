package workspace

import (
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/stretchr/testify/assert"
)

func TestPlainWorkspaceInventory(t *testing.T) {
	expired := types.NewTime(time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC))
	entries := []*provider.Workspace{{
		ID: "work space", UID: "uid", DisplayName: "My project",
		Provider:          provider.WorkspaceProviderConfig{Name: "local"},
		Source:            provider.WorkspaceSource{LocalFolder: "/project"},
		LastUsedTimestamp: types.Now(), ExpiresAt: &expired, OnExpiry: workspace.OnExpiryDelete,
	}}
	failures := map[string]workspacelogs.HookFailure{
		"uid": {Hook: "postCreateCommand", RunID: "run'one"},
	}
	out := captureStdout(t, func() { printPlainWorkspaces("my context", entries, failures) })
	for _, value := range []string{
		"My project (work space)", "/project", "local", "Last Used",
		"overdue since 2020-01-02T03:04:05Z (DELETE)", "postCreateCommand failed",
		`devsy --context 'my context' workspace logs 'work space' --source setup --run 'run'"'"'one'`,
	} {
		assert.Contains(t, out, value)
	}
	for _, value := range []string{"Machine", "IDE", "Platform", "Age"} {
		assert.NotContains(t, out, value)
	}
}

func TestPlainWorkspaceInventoryEmptyAndUnknownSetup(t *testing.T) {
	empty := captureStdout(t, func() { printPlainWorkspaces("default", nil, nil) })
	assert.Contains(t, empty, "No workspaces found")
	assert.Contains(t, empty, "devsy workspace up <source>")
	out := captureStdout(t, func() {
		printPlainWorkspaces(
			"default",
			[]*provider.Workspace{{ID: "ordinary", LastUsedTimestamp: types.Now()}},
			nil,
		)
	})
	assert.Contains(t, out, "ordinary")
	assert.NotContains(t, out, "Setup")
	assert.NotContains(t, out, "passed")
	assert.NotContains(t, out, "Expires")
}
