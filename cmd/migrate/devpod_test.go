package migrate

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/devpodimport"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const manifest = `
name: tool
version: v0.0.1
options:
  TOKEN:
    password: true
exec:
  command: ["${COMMAND}"]
`

func write(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := os.DirFS(root)
	files := map[string]string{}
	walk := func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(tree, path)
		files[path] = string(data)
		return err
	}
	require.NoError(t, fs.WalkDir(tree, ".", walk))
	return files
}

func TestDevPodPlanThenApply(t *testing.T) {
	devsyHome, devpodHome := t.TempDir(), t.TempDir()
	t.Setenv(config.EnvHome, devsyHome)
	t.Setenv(config.EnvConfig, "")
	t.Setenv("DEVPOD_CONFIG", "")
	manifestPath := filepath.Join(t.TempDir(), "provider.yaml")
	write(t, manifestPath, manifest)
	write(t, filepath.Join(devpodHome, "config.yaml"), `
contexts:
  work:
    defaultProvider: tool
    options:
      TELEMETRY: {value: "false"}
    providers:
      tool:
        options:
          TOKEN: {value: "s3cret", userProvided: true}
`)
	write(t, filepath.Join(devpodHome, "contexts", "work", "providers", "tool", "provider.json"),
		`{"name":"tool","source":{"file":"`+filepath.ToSlash(manifestPath)+`"}}`)
	before := snapshot(t, devpodHome)
	out := &bytes.Buffer{}
	cmd := &devPodCmd{
		GlobalFlags: &flags.GlobalFlags{ResultFormat: output.ModePlain},
		devPodHome:  devpodHome,
		resolve:     devpodimport.ResolveManifest,
		out:         out,
	}

	require.NoError(t, cmd.run(context.Background()))

	assert.Contains(t, out.String(), "nothing has been changed")
	assert.NotContains(t, out.String(), "s3cret")
	assert.NoFileExists(t, filepath.Join(devsyHome, "config.yaml"))

	cmd.apply = true
	require.NoError(t, cmd.run(context.Background()))

	devsyConfig, err := config.LoadConfig("work", "")
	require.NoError(t, err)
	assert.Equal(t, "tool", devsyConfig.Current().DefaultProvider)
	assert.Equal(t, "false", devsyConfig.ContextOption(config.ContextOptionTelemetry))
	assert.Equal(t, "s3cret", devsyConfig.ProviderOptions("tool")["TOKEN"].Value)
	assert.True(t, provider.ProviderExists("work", "tool"))
	assert.Equal(t, before, snapshot(t, devpodHome))
}
