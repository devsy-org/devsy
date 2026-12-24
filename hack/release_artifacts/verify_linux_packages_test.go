package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func writeAsar(t *testing.T, packageJSON string) string {
	t.Helper()
	header := `{"files":{"package.json":{"offset":"0","size":` +
		strconv.Itoa(len(packageJSON)) + `}}}`
	padded := len(header) + (4-len(header)%4)%4
	var out []byte
	for _, v := range []int{4, padded + 8, padded + 4, len(header)} {
		out = binary.LittleEndian.AppendUint32(out, uint32(v)) // #nosec G115 -- tiny fixture
	}
	out = append(out, header...)
	out = append(out, make([]byte, padded-len(header))...)
	out = append(out, packageJSON...)
	path := filepath.Join(t.TempDir(), "app.asar")
	require.NoError(t, os.WriteFile(path, out, 0o600))
	return path
}

func TestVerifyPackagedName(t *testing.T) {
	archive := writeAsar(t, `{"desktopName":"sh.devsy.app.desktop"}`)
	require.NoError(t, verifyPackagedName(archive, "sh.devsy.app.desktop"))
	require.ErrorContains(t, verifyPackagedName(archive, "other.desktop"), "bundled desktopName")
}

func TestFindLinuxPackagesNeedsAllThree(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.AppImage", "a.deb"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
	}
	_, err := findLinuxPackages(dir)
	require.ErrorContains(t, err, "*.rpm")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.rpm"), nil, 0o600))
	pkgs, err := findLinuxPackages(dir)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "a.deb"), pkgs.deb)
}
