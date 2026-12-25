package installscript

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrefersTheCompressedDownload(t *testing.T) {
	var packed bytes.Buffer
	writer := gzip.NewWriter(&packed)
	if _, err := writer.Write([]byte(fakeBinary)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	name := hostAsset() + "-compressed.gz"
	assets := allAssets()
	assets[name] = packed.String()
	release := newFakeRelease(t, assets, map[string]string{name: checksumFor(assets[name])})
	env := installEnv(t, release.URL)
	installDir := strings.TrimPrefix(env[0], "DEVSY_INSTALL_DIR=")

	stdout, stderr, err := runInstall(t, env...)
	if err != nil {
		t.Fatalf("install failed: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}

	requireSingleRequest(t, release, "/latest/download/"+name)
	content, err := os.ReadFile(filepath.Join(installDir, "devsy"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != fakeBinary {
		t.Errorf("installed content mismatch: %q", content)
	}
	if !strings.Contains(stdout, "Checksum verified.") {
		t.Errorf("stdout missing checksum confirmation:\n%s", stdout)
	}
}
