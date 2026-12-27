package config

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExtendsImageReferenceCannotReadTheEnvironment(t *testing.T) {
	t.Setenv("DEVSY_EXTENDS_CANARY", "canary")
	for _, ref := range []string{
		"127.0.0.1:1/x-${localEnv:DEVSY_EXTENDS_CANARY}:latest",
		"oci://${localEnv:DEVSY_EXTENDS_CANARY}.example/base",
		"${localEnv:DEVSY_EXTENDS_CANARY}/base",
	} {
		path := filepath.Join(t.TempDir(), "devcontainer.json")
		require.NoError(t, os.WriteFile(path, []byte(`{"extends":"`+ref+`"}`), 0o600))
		_, err := ParseDevContainerJSONFile(context.Background(), path)
		require.ErrorIs(t, err, ErrExtendsEnvironment, ref)
	}
}
