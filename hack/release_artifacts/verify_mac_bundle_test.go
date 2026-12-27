package main

import (
	"bytes"
	"debug/macho"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeMachO(t *testing.T, path string, cpu macho.Cpu) {
	t.Helper()
	var buf bytes.Buffer
	header := macho.FileHeader{Magic: macho.Magic64, Cpu: cpu, Type: macho.TypeExec}
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, header))
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(0)))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o600))
}

func TestVerifyMacBundle(t *testing.T) {
	app := filepath.Join(t.TempDir(), "Devsy.app")
	writeMachO(t, filepath.Join(app, "Contents", "MacOS", "Devsy"), macho.CpuArm64)
	require.NoError(t, os.WriteFile(filepath.Join(app, "Contents", "PkgInfo"), []byte("AP"), 0o600))
	require.NoError(t, verifyMacBundle(app, ArchARM64))

	writeMachO(t, filepath.Join(app, "Contents", "Resources", "pty.node"), macho.CpuAmd64)
	err := verifyMacBundle(app, ArchARM64)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pty.node")
}

func TestVerifyMacBundleRejectsEmptyApp(t *testing.T) {
	require.Error(t, verifyMacBundle(t.TempDir(), ArchARM64))
}
