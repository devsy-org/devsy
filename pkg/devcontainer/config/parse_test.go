package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const (
	parseTestName = "test"
)

func writeSecretsConfig(t *testing.T) string {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "devcontainer.json")
	raw := `{
		"name": "test-secrets",
		"secrets": {
			"MY_TOKEN": {
				"description": "API token",
				"documentationUrl": "https://example.com/docs"
			},
			"EMPTY_SECRET": {}
		}
	}`
	// #nosec G306 -- test file
	if err := os.WriteFile(configPath, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	return configPath
}

func assertMyTokenSecret(t *testing.T, secrets map[string]SecretConfig) {
	t.Helper()
	myToken, ok := secrets["MY_TOKEN"]
	if !ok {
		t.Fatal("expected MY_TOKEN secret")
	}
	if myToken.Description != "API token" {
		t.Errorf("expected description 'API token', got %q", myToken.Description)
	}
	if myToken.DocumentationUrl != "https://example.com/docs" {
		t.Errorf(
			"expected documentationUrl 'https://example.com/docs', got %q",
			myToken.DocumentationUrl,
		)
	}
}

func assertEmptySecret(t *testing.T, secrets map[string]SecretConfig) {
	t.Helper()
	empty, ok := secrets["EMPTY_SECRET"]
	if !ok {
		t.Fatal("expected EMPTY_SECRET secret")
	}
	if empty.Description != "" || empty.DocumentationUrl != "" {
		t.Errorf("expected empty SecretConfig, got %+v", empty)
	}
}

func TestParseSecrets(t *testing.T) {
	configPath := writeSecretsConfig(t)

	cfg, err := ParseDevContainerJSONFile(context.Background(), configPath)
	if err != nil {
		t.Fatal(err)
	}

	if len(cfg.Secrets) != 2 {
		t.Fatalf("expected 2 secrets, got %d", len(cfg.Secrets))
	}
	assertMyTokenSecret(t, cfg.Secrets)
	assertEmptySecret(t, cfg.Secrets)
}

func TestSecretsRoundTrip(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := &DevContainerConfig{
		DevContainerConfigBase: DevContainerConfigBase{
			Name: "round-trip",
			Secrets: map[string]SecretConfig{
				"DB_PASSWORD": {Description: "database password"},
			},
		},
	}
	cfg.Origin = filepath.Join(tmpDir, "devcontainer.json")

	if err := SaveDevContainerJSON(cfg); err != nil {
		t.Fatal(err)
	}

	loaded, err := ParseDevContainerJSONFile(context.Background(), cfg.Origin)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Secrets) != 1 {
		t.Fatalf("expected 1 secret after round-trip, got %d", len(loaded.Secrets))
	}
	if loaded.Secrets["DB_PASSWORD"].Description != "database password" {
		t.Errorf(
			"expected 'database password', got %q",
			loaded.Secrets["DB_PASSWORD"].Description,
		)
	}
}

func TestSaveDevContainerJSON(t *testing.T) {
	type args struct {
		config *DevContainerConfig
	}
	tests := []struct {
		name     string
		args     args
		wantErr  bool
		wantJSON string
	}{
		{
			name: "test omit build field in devcontainer.json",
			args: args{
				config: &DevContainerConfig{
					ImageContainer: ImageContainer{
						Image: parseTestName,
					},
				},
			},
			wantErr:  false,
			wantJSON: `{"image":"` + parseTestName + `"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir, err := os.MkdirTemp(os.TempDir(), "test-devcontainer")
			if err != nil {
				t.Fatalf("Failed to create temp dir: %v", err)
			}
			defer func() { _ = os.RemoveAll(tmpDir) }()

			tt.args.config.Origin = filepath.Join(tmpDir, "devcontainer.json")

			if err := SaveDevContainerJSON(tt.args.config); (err != nil) != tt.wantErr {
				t.Errorf("SaveDevContainerJSON() error = %v, wantErr %v", err, tt.wantErr)
			}

			contents, err := os.ReadFile(tt.args.config.Origin)
			if err != nil {
				t.Fatalf("Failed to read file contents: %v", err)
			}
			if string(contents) != tt.wantJSON {
				t.Errorf("Expected JSON = %v, got %v", tt.wantJSON, string(contents))
			}
		})
	}
}

func TestFindDevContainerConfigs(t *testing.T) {
	tmpDir := t.TempDir()

	configs := []string{
		pythonConfigPath,
		nodeConfigPath,
	}

	for _, cfg := range configs {
		fullPath := filepath.Join(tmpDir, cfg)
		// #nosec G301 -- TODO Consider using a more secure permission setting and ownership if needed.
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		// #nosec G306 -- TODO Consider using a more secure permission setting and ownership if needed.
		if err := os.WriteFile(
			fullPath,
			[]byte(`{"name":"`+parseTestName+`"}`),
			0o644,
		); err != nil {
			t.Fatal(err)
		}
	}

	found, err := findDevContainerConfigs(tmpDir)
	if err != nil {
		t.Fatal(err)
	}

	if len(found) != 2 {
		t.Errorf("expected 2 configs, got %d", len(found))
	}
}

func writeNamedConfigs(t *testing.T, tmpDir string, configs map[string]string) {
	t.Helper()
	for cfg, content := range configs {
		fullPath := filepath.Join(tmpDir, cfg)
		// #nosec G301 -- TODO Consider using a more secure permission setting and ownership if needed.
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		// #nosec G306 -- TODO Consider using a more secure permission setting and ownership if needed.
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestListDevContainerIDs(t *testing.T) {
	tmpDir := t.TempDir()

	configs := map[string]string{
		pythonConfigPath: pythonConfigContent,
		nodeConfigPath:   `{"name":"Node"}`,
	}

	writeNamedConfigs(t, tmpDir, configs)

	ids, err := ListDevContainerIDs(tmpDir)
	if err != nil {
		t.Fatal(err)
	}

	if len(ids) != 2 {
		t.Errorf("expected 2 IDs, got %d: %v", len(ids), ids)
	}

	hasNode, hasPython := false, false
	for _, id := range ids {
		if id == "node" {
			hasNode = true
		}
		if id == "python" {
			hasPython = true
		}
	}

	if !hasNode || !hasPython {
		t.Errorf("expected 'node' and 'python' IDs, got: %v", ids)
	}
}

const (
	pythonConfigPath    = ".devcontainer/python/devcontainer.json"
	nodeConfigPath      = ".devcontainer/node/devcontainer.json"
	pythonConfigContent = `{"name":"Python"}`
	customConfigPath    = "custom.json"
	rootConfigPath      = ".devcontainer/devcontainer.json"
	skevetterConfigPath = ".devcontainer/skevetter/devcontainer.json"
	skevetterContent    = `{"name":"Skevetter"}`
	selectorErrorKind   = "selector error"
	errorKind           = "error"
	nilKind             = "nil"
	configKind          = "config"
)

type parseDiscoveryCase struct {
	name       string
	files      map[string]string
	configPath string
	options    *ParseOptions
	wantName   string
	want       string
}

func runParseDiscoveryCase(t *testing.T, tc parseDiscoveryCase) {
	t.Helper()
	tmpDir := t.TempDir()
	writeNamedConfigs(t, tmpDir, tc.files)

	var config *DevContainerConfig
	var err error
	if tc.options == nil {
		config, err = ParseDevContainerJSON(context.Background(), tmpDir, tc.configPath)
	} else {
		config, err = ParseDevContainerJSONWithOptions(
			context.Background(), tmpDir, tc.configPath, *tc.options,
		)
	}
	assertParseDiscovery(t, tc, config, err)
}

func assertParseDiscovery(
	t *testing.T,
	tc parseDiscoveryCase,
	config *DevContainerConfig,
	err error,
) {
	t.Helper()
	switch tc.want {
	case errorKind, selectorErrorKind:
		assertParseDiscoveryError(t, tc.want, err)
	default:
		if err != nil {
			t.Fatal(err)
		}
		assertParsedConfig(t, tc, config)
	}
}

func assertParsedConfig(t *testing.T, tc parseDiscoveryCase, config *DevContainerConfig) {
	t.Helper()
	switch tc.want {
	case nilKind:
		if config != nil {
			t.Error("expected nil config")
		}
	case configKind:
		if config == nil {
			t.Error("expected config, got nil")
		}
	default:
		if config.Name != tc.wantName {
			t.Errorf("expected %s, got %s", tc.wantName, config.Name)
		}
	}
}

func assertParseDiscoveryError(t *testing.T, want string, err error) {
	t.Helper()
	if want == errorKind && err == nil {
		t.Error("expected error, got nil")
	}
	if want == selectorErrorKind && (err == nil || err.Error() != "selector failed") {
		t.Errorf("expected selector error, got %v", err)
	}
}

func failingSelector([]string) (string, error) {
	return "", errors.New("selector failed")
}

func TestParseDevContainerJSONDiscovery(t *testing.T) {
	multiple := map[string]string{
		pythonConfigPath: pythonConfigContent,
		nodeConfigPath:   `{"name":"Node"}`,
	}
	cases := []parseDiscoveryCase{
		{
			name:       "explicit path",
			files:      map[string]string{customConfigPath: `{"name":"Custom"}`},
			configPath: customConfigPath,
			wantName:   "Custom",
		},
		{name: "explicit path not found", configPath: "missing.json", want: errorKind},
		{
			name:     rootConfigPath,
			files:    map[string]string{rootConfigPath: `{"name":"Standard"}`},
			wantName: "Standard",
		},
		{
			name:     ".devcontainer.json",
			files:    map[string]string{".devcontainer.json": `{"name":"Root"}`},
			wantName: "Root",
		},
		{
			name:     "single subfolder",
			files:    map[string]string{pythonConfigPath: pythonConfigContent},
			wantName: "Python",
		},
		{
			name:     "multiple subfolders with selector",
			files:    multiple,
			options:  &ParseOptions{Selector: SelectByID("python")},
			wantName: "Python",
		},
		{name: "multiple subfolders without selector", files: multiple, want: configKind},
		{
			name:    selectorErrorKind,
			files:   multiple,
			options: &ParseOptions{Selector: failingSelector},
			want:    selectorErrorKind,
		},
		{name: "no config found", want: nilKind},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { runParseDiscoveryCase(t, tc) })
	}
}

func TestParseDevContainerJSONWithOptions_ExplicitSelection(t *testing.T) {
	rootAndNested := map[string]string{
		rootConfigPath:      `{"name":"Root"}`,
		skevetterConfigPath: skevetterContent,
	}
	cases := []parseDiscoveryCase{
		{
			name:     "nested id is selected despite root config present",
			files:    rootAndNested,
			options:  &ParseOptions{Selector: SelectByID("skevetter"), ForceSelect: true},
			wantName: "Skevetter",
		},
		{
			name:     "root config shadows nested id without explicit selection",
			files:    rootAndNested,
			options:  &ParseOptions{Selector: SelectByID("skevetter")},
			wantName: "Root",
		},
		{
			name:    "mismatched id errors even with single config",
			files:   map[string]string{skevetterConfigPath: skevetterContent},
			options: &ParseOptions{Selector: SelectByID("does-not-exist"), ForceSelect: true},
			want:    errorKind,
		},
		{
			name: "explicit path still wins over explicit selection",
			files: map[string]string{
				skevetterConfigPath: skevetterContent,
				customConfigPath:    `{"name":"Custom"}`,
			},
			configPath: customConfigPath,
			options:    &ParseOptions{Selector: SelectByID("skevetter"), ForceSelect: true},
			wantName:   "Custom",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { runParseDiscoveryCase(t, tc) })
	}
}
