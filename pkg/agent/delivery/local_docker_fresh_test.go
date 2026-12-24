//go:build !windows

package delivery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeliverPreStartChecksVersionOnlyForExistingVolume(t *testing.T) {
	cases := []struct {
		name       string
		inspect    string
		wantChecks int
	}{
		{name: "new volume", inspect: "exit 1", wantChecks: 0},
		{name: "existing volume", inspect: "exit 0", wantChecks: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			calls := filepath.Join(dir, "calls")
			fake := filepath.Join(dir, "docker")
			script := "#!/bin/sh\necho \"$*\" >> " + calls + "\n" +
				"if [ \"$1 $2\" = 'volume inspect' ]; then " + tc.inspect + "; fi\n" +
				"cat >/dev/null\n"
			require.NoError(t, writeExecutable(fake, script))

			err := (&LocalDockerDelivery{DockerCommand: fake}).DeliverPreStart(
				t.Context(),
				PreStartOptions{
					WorkspaceID:  "ws",
					RunOptions:   &driver.RunOptions{},
					BinarySource: fakeBinarySource,
					Arch:         testArch,
				},
			)

			require.NoError(t, err)
			logged, err := os.ReadFile(calls) //nolint:gosec // test file
			require.NoError(t, err)
			assert.Equal(t, tc.wantChecks, strings.Count(string(logged), "--version 2>/dev/null"))
			assert.Contains(t, string(logged), "devsy-agent-init-devsy-agent-ws")
		})
	}
}

func writeExecutable(path, script string) error {
	return os.WriteFile(path, []byte(script), 0o700) //nolint:gosec // test double
}
