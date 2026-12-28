package setup

import (
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/stretchr/testify/require"
)

func TestArgvHookResolvesExecutableInWorkspace(t *testing.T) {
	for _, executable := range []string{"./bootstrap", "bootstrap"} {
		t.Run(executable, func(t *testing.T) {
			p := testParams(t, t.Context(), types.LifecycleHook{"": {executable, "with spaces"}})
			dir := p.env.workspaceFolder
			p.env.remoteEnv = map[string]string{pathEnv: dir}
			require.NoError(t, writeExecutableFile(
				filepath.Join(dir, "bootstrap"), []byte("#!/bin/sh\n: > \"$1\"\n"),
			))

			require.NoError(t, runHook(p))
			require.FileExists(t, filepath.Join(dir, "with spaces"))
		})
	}
}
