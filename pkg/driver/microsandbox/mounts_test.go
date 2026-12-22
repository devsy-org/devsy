package microsandbox

import (
	"os"
	"path/filepath"
	"testing"

	devcontainerconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
)

func TestBindMountValidation(t *testing.T) {
	for _, m := range []*devcontainerconfig.Mount{
		nil,
		{Source: "", Target: ""},
		{Source: "", Target: testBindDst},
		{Source: testBindSrc, Target: ""},
	} {
		require.Nil(t, bindMount(m))
	}
}

func TestBindMountConversion(t *testing.T) {
	rw := bindMount(&devcontainerconfig.Mount{Source: testBindSrc, Target: testBindDst})
	require.Equal(t, &volumeMount{Source: testBindSrc, Target: testBindDst, ReadOnly: false}, rw)

	ro := bindMount(
		&devcontainerconfig.Mount{Source: testBindSrc, Target: testBindDst, Other: []string{"ro"}},
	)
	require.Equal(t, &volumeMount{Source: testBindSrc, Target: testBindDst, ReadOnly: true}, ro)
}

func TestMountArgsUsesMountFileForSingleFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(file, link))

	for source, flag := range map[string]string{
		file:                       "--mount-file",
		link:                       "--mount-file",
		dir:                        "--mount-dir",
		filepath.Join(dir, "gone"): "--mount-dir",
	} {
		mount := bindMount(&devcontainerconfig.Mount{Source: source, Target: testBindDst})
		require.Equal(
			t,
			[]string{flag, source + ":" + testBindDst},
			mountArgs([]volumeMount{*mount}),
		)
	}
}
