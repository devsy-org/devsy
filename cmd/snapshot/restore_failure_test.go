package snapshot

import (
	"context"
	"errors"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
)

func TestFailedRestoreRemovesTheIncompleteWorkspace(t *testing.T) {
	var removed []string
	previous := deleteWorkspace
	deleteWorkspace = func(_ context.Context, opts workspace.DeleteOptions) (string, error) {
		removed = append(removed, opts.Args...)
		return "", nil
	}
	t.Cleanup(func() { deleteWorkspace = previous })
	cause := errors.New("pull failed")
	logs := log.InitTestObserved(t, zapcore.WarnLevel)

	err := removeFailedRestore(context.Background(), &config.Config{},
		&provider.Workspace{
			ID:     "go",
			Source: provider.WorkspaceSource{Snapshot: "localhost:5000/snaps:go-1"},
		}, cause)

	require.ErrorIs(t, err, cause)
	assert.Equal(t, 1, logs.FilterMessageSnippet("localhost is the workspace itself").Len())
	assert.Equal(t, []string{"go"}, removed)
}

func TestLoopbackRegistry(t *testing.T) {
	for ref, want := range map[string]bool{
		"localhost:5000/a:b": true,
		"127.0.0.1:5000/a:b": true,
		"[::1]:5000/a:b":     true,
		"ghcr.io/a/b:c":      false,
		"10.0.0.2:5000/a:b":  false,
	} {
		assert.Equal(t, want, isLoopbackRegistry(ref), ref)
	}
}
