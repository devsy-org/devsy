package secrets

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/devcontainer/jsoncdepth"
	"github.com/stretchr/testify/require"
)

func TestParseProjectConfig(t *testing.T) {
	cfg, err := ParseProjectConfig([]byte(`
secretSources:
  - name: project
    type: sops
    path: ./secrets.enc.yaml
secrets:
  - sops:project/API_TOKEN
`))
	require.NoError(t, err)
	require.Len(t, cfg.SecretSources, 1)
	require.Equal(t, "project", cfg.SecretSources[0].Name)
	require.Equal(t, []string{"sops:project/API_TOKEN"}, cfg.Secrets)
}

func TestParseProjectConfig_DevContainerCustomizations(t *testing.T) {
	cfg, err := ParseProjectConfig([]byte(`{
  // DevContainer with devsy customizations
  "name": "my-project",
  "image": "mcr.microsoft.com/devcontainers/base:ubuntu",
  "customizations": {
    "devsy": {
      "secretSources": [
        {
          "name": "project",
          "type": "sops",
          "path": "./secrets.enc.yaml",
        },
      ],
      "secrets": [
        "sops:project/API_KEY",
      ],
    },
  },
}`))
	require.NoError(t, err)
	require.NotNil(t, cfg)
	require.Len(t, cfg.SecretSources, 1)
	require.Equal(t, "project", cfg.SecretSources[0].Name)
	require.Equal(t, []string{"sops:project/API_KEY"}, cfg.Secrets)
}

func TestParseProjectConfig_DevContainerWithoutCustomizations(t *testing.T) {
	cfg, err := ParseProjectConfig([]byte(`{
  "name": "my-project",
  "image": "ubuntu",
  "customizations": {
    "vscode": {
      "extensions": ["golang.go"]
    }
  }
}`))
	require.NoError(t, err)
	require.Nil(t, cfg)
}

func TestParseProjectConfigDevContainerOutcomes(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantNil bool
		wantErr string
	}{
		{name: "empty devsy object", input: `{"customizations": {"devsy": {}}}`},
		{name: "null devsy value", input: `{"customizations": {"devsy": null}}`},
		{name: "customizations without devsy", input: `{"customizations": {}}`, wantNil: true},
		{
			name:    "devsy of the wrong type",
			input:   `{"customizations": {"devsy": "x"}}`,
			wantNil: true,
			wantErr: "parse customizations.devsy",
		},
		{
			name:    "devsy with an undefined source",
			input:   `{"customizations": {"devsy": {"secrets": ["sops:missing/KEY"]}}}`,
			wantNil: true,
			wantErr: "undefined source",
		},
		{name: "json without customizations", input: `{"name": "x"}`, wantNil: true},
		{
			name:    "customizations that is not an object",
			input:   `{"customizations": 5}`,
			wantNil: true,
		},
		{name: "null customizations", input: `{"customizations": null}`, wantNil: true},
		{
			name:    "specification secrets without customizations",
			input:   `{"image": "ubuntu", "secrets": {"API_TOKEN": {"description": "token"}}}`,
			wantNil: true,
		},
		{name: "empty specification secrets", input: `{"secrets": {}}`, wantNil: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := ParseProjectConfig([]byte(tt.input))

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			if tt.wantNil {
				require.Nil(t, cfg)
				return
			}
			require.Equal(t, &ProjectConfig{}, cfg)
		})
	}
}

func TestProjectConfigRejectsUndefinedSource(t *testing.T) {
	_, err := ParseProjectConfig([]byte(`secrets: [sops:missing/API_TOKEN]`))
	require.ErrorContains(t, err, "undefined source")
}

func TestCleanProjectSourcePath(t *testing.T) {
	clean, err := CleanProjectSourcePath("./config/secrets.enc.yaml")
	require.NoError(t, err)
	require.Equal(t, "config/secrets.enc.yaml", clean)

	for _, bad := range []string{
		"",
		"/config/secrets.enc.yaml",
		"/secrets.enc.yaml",
		"/etc/passwd",
		`C:\secrets.enc.yaml`,
		`\\server\share\secrets.enc.yaml`,
		"../secret",
		"a/../../secret",
		"..",
		".",
	} {
		_, err := CleanProjectSourcePath(bad)
		require.Error(t, err, bad)
	}
	for _, good := range []string{
		"./secrets.enc.yaml",
		"config/secrets.enc.yaml",
		"secrets.enc.yaml",
	} {
		clean, err := CleanProjectSourcePath(good)
		require.NoError(t, err, good)
		require.False(t, filepath.IsAbs(clean))
	}
}

func TestLoadProjectConfigFromRoot_DevContainerCustomizations(t *testing.T) {
	root := t.TempDir()
	devcontainerDir := filepath.Join(root, ".devcontainer")
	require.NoError(t, os.MkdirAll(devcontainerDir, 0o750))
	require.NoError(t, os.WriteFile(
		filepath.Join(devcontainerDir, "devcontainer.json"),
		[]byte(`{
  "customizations": {
    "devsy": {
      "secretSources": [
        {"name": "project", "type": "sops", "path": "secrets.enc.yaml"}
      ],
      "secrets": ["sops:project/KEY"]
    }
  }
}`),
		0o600,
	))

	cfg, found, err := LoadProjectConfigFromRootWithOptions(root, "", "")
	require.NoError(t, err)
	require.True(t, found)
	require.NotNil(t, cfg)
	require.Len(t, cfg.SecretSources, 1)
	require.Equal(t, "project", cfg.SecretSources[0].Name)
	require.Equal(t, []string{"sops:project/KEY"}, cfg.Secrets)
}

func TestResolveProjectSourcePathRejectsSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation commonly requires elevated privileges on Windows")
	}
	root := t.TempDir()
	outside := t.TempDir()
	outsideSecret := filepath.Join(outside, "secret.yaml")
	require.NoError(t, os.WriteFile(outsideSecret, []byte("secret"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "config"), 0o700))
	require.NoError(t, os.Symlink(outsideSecret, filepath.Join(root, "config", "secret.yaml")))

	_, err := ResolveProjectSourcePath(root, "config/secret.yaml")
	require.ErrorContains(t, err, "escapes the repository root")
}

func TestParseProjectConfigRefusesDeeplyNestedJSONC(t *testing.T) {
	hostile := []byte(strings.Repeat("[", 1048574))
	cfg, err := ParseProjectConfig(hostile)
	require.ErrorIs(t, err, jsoncdepth.ErrTooDeep)
	require.Nil(t, cfg)

	wrapped := []byte(`{"customizations": {"devsy": ` + strings.Repeat("{\"a\":", 100000))
	cfg, err = ParseProjectConfig(wrapped)
	require.ErrorIs(t, err, jsoncdepth.ErrTooDeep)
	require.Nil(t, cfg)
}
