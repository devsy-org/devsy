package docker

import (
	"context"
	"errors"
	"testing"

	hostdocker "github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/stretchr/testify/require"
)

func TestDockerStdinUsesEngineClient(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	old := openExecClient
	t.Cleanup(func() { openExecClient = old })
	want := errors.New("engine client reached")
	openExecClient = func(context.Context) (*hostdocker.Client, error) { return nil, want }
	for _, input := range [][]byte{nil, {}, []byte("prompt canary")} {
		_, err := (CLI{}).RunStream(t.Context(), "workspace-id", StreamRequest{
			Env: []string{"SECRET=env canary"}, Stdin: input,
		})
		require.ErrorIs(t, err, want)
	}
	_, err := (CLI{}).RunStream(t.Context(), "workspace-id", StreamRequest{
		Stdin: make([]byte, provider.MaxExecStdin+1),
	})
	require.ErrorIs(t, err, provider.ErrInvalidExec)
}
