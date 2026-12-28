package devcontainer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/compose"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
)

const (
	testComposeVersion = "2.30.0"
	testRunnerID       = "random-runner-id"
	testEnvName        = "env-name"
	testYamlName       = "yaml-name"
)

// newResolveRunner builds a runner wired to a temp workspace with the devcontainer
// config rooted at <workspace>/.devcontainer/devcontainer.json.
func newResolveRunner(t *testing.T) (*runner, string) {
	t.Helper()
	ws := t.TempDir()
	configDir := filepath.Join(ws, ".devcontainer")
	if err := os.MkdirAll(configDir, 0o750); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	r := &runner{
		localWorkspaceFolder: ws,
		id:                   testRunnerID,
	}
	return r, configDir
}

func writeComposeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	writeFile(t, path, body)
	return path
}

func resolveProject(t *testing.T, r *runner, configDir string, files ...string) (string, error) {
	t.Helper()
	parsed := &config.SubstitutedConfig{Config: &config.DevContainerConfig{
		Origin:            filepath.Join(configDir, "devcontainer.json"),
		DockerComposeFile: files,
	}}
	projFiles, err := r.dockerComposeProjectFiles(parsed)
	if err != nil {
		return "", err
	}
	helper := &compose.ComposeHelper{Version: testComposeVersion}
	project, err := r.loadComposeProject(t.Context(), helper, parsed, projFiles)
	if err != nil {
		return "", err
	}
	return project.Name, nil
}

func TestComposeRunServicesAcceptsExplicitProfileService(t *testing.T) {
	t.Setenv("COMPOSE_PROFILES", "")
	r, configDir := newResolveRunner(t)
	composeFile := writeComposeFile(t, configDir, "compose.yml", `services:
  app:
    image: alpine
  db:
    image: postgres
    profiles: [data]
  db-admin:
    image: adminer
    profiles: [data]
`)
	parsed := &config.SubstitutedConfig{Config: &config.DevContainerConfig{}}
	parsed.Config.Service = app
	parsed.Config.RunServices = []string{"db"}

	project, err := r.loadComposeProject(
		t.Context(),
		&compose.ComposeHelper{Version: testComposeVersion},
		parsed,
		composeProjectFiles{composeFiles: []string{composeFile}},
	)
	require.NoError(t, err)
	require.Contains(t, project.Services, app)
	require.Equal(t, []string{app, "db"}, r.onlyRunServices(nil, parsed))
}

// unsetComposeProjectNameEnv ensures COMPOSE_PROJECT_NAME is absent from the
// environment (not merely empty: compose-go treats a shell variable that is
// present-but-empty differently from one that was never exported).
func unsetComposeProjectNameEnv(t *testing.T) {
	t.Helper()
	prev, wasSet := os.LookupEnv(compose.ComposeProjectNameEnv)
	if err := os.Unsetenv(compose.ComposeProjectNameEnv); err != nil {
		t.Fatalf("unsetenv: %v", err)
	}
	t.Cleanup(func() {
		if wasSet {
			if err := os.Setenv(compose.ComposeProjectNameEnv, prev); err != nil {
				t.Fatalf("restore env: %v", err)
			}
		}
	})
}

func TestResolveComposeProjectName(t *testing.T) {
	cases := []struct {
		name     string
		envName  string
		envBody  string
		yamlBody string
		want     string
	}{
		{
			name:     "shell env overrides everything",
			envName:  "shell-name",
			want:     "shell-name",
			yamlBody: "name: " + testYamlName + "\nservices: {}\n",
			envBody:  "COMPOSE_PROJECT_NAME=" + testEnvName + "\n",
		},
		{
			name:     "env file overrides yaml name",
			want:     testEnvName,
			envBody:  "COMPOSE_PROJECT_NAME=" + testEnvName + "\n",
			yamlBody: "name: " + testYamlName + "\nservices: {}\n",
		},
		{
			name:     "yaml name used when no env",
			want:     testYamlName,
			yamlBody: "name: " + testYamlName + "\nservices: {}\n",
		},
		{
			name:     "interpolated yaml name is resolved, not read raw",
			want:     testYamlName,
			yamlBody: "name: ${UNSET_NAME_VAR:-" + testYamlName + "}\nservices: {}\n",
		},
		{
			name:     "falls back to sanitized runner id when no source",
			want:     testRunnerID,
			yamlBody: "services: {}\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.envName != "" {
				t.Setenv(compose.ComposeProjectNameEnv, tc.envName)
			} else {
				unsetComposeProjectNameEnv(t)
			}
			r, configDir := newResolveRunner(t)
			composeFile := writeComposeFile(t, configDir, "compose.yml", tc.yamlBody)
			if tc.envBody != "" {
				writeComposeFile(t, configDir, ".env", tc.envBody)
			}
			got, err := resolveProject(t, r, configDir, composeFile)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveComposeProjectName_ShellEnvSetEmptyBlocksEnvFile(t *testing.T) {
	t.Setenv(compose.ComposeProjectNameEnv, "")
	r, configDir := newResolveRunner(t)
	composeFile := writeComposeFile(
		t, configDir, "compose.yml", "name: "+testYamlName+"\nservices: {}\n",
	)
	writeComposeFile(t, configDir, ".env", "COMPOSE_PROJECT_NAME="+testEnvName+"\n")

	got, err := resolveProject(t, r, configDir, composeFile)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != testYamlName {
		t.Errorf("got %q, want %q", got, testYamlName)
	}
}

func TestResolveComposeProjectName_MultiFileLastNameWins(t *testing.T) {
	unsetComposeProjectNameEnv(t)
	r, configDir := newResolveRunner(t)
	base := writeComposeFile(t, configDir, "base.yml", "name: base-app\nservices: {}\n")
	over := writeComposeFile(t, configDir, "override.yml", "name: override-app\nservices: {}\n")

	got, err := resolveProject(t, r, configDir, base, over)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "override-app" {
		t.Errorf("got %q, want %q", got, "override-app")
	}
}

func TestComposeProjectInterpolatesTheNamePassedToDocker(t *testing.T) {
	for _, tc := range []struct {
		name    string
		envBody string
		project string
	}{
		{name: "workspace fallback", project: testRunnerID},
		{
			name:    "dotenv interpolates a shell variable",
			envBody: "COMPOSE_PROJECT_NAME=${DEVSY_TEST_STACK_NAME}\n",
			project: testEnvName,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			unsetComposeProjectNameEnv(t)
			t.Setenv("DEVSY_TEST_STACK_NAME", testEnvName)
			r, configDir := newResolveRunner(t)
			base := writeComposeFile(t, r.localWorkspaceFolder, "compose.yaml", `services:
  app:
    image: alpine
`)
			override := writeComposeFile(t, configDir, "compose.dev.yaml", `services:
  app:
    image: local/${COMPOSE_PROJECT_NAME}:dev
`)
			if tc.envBody != "" {
				writeComposeFile(t, configDir, ".env", tc.envBody)
			}
			parsed := &config.SubstitutedConfig{Config: &config.DevContainerConfig{
				DockerComposeFile: []string{base, override},
				Origin:            filepath.Join(configDir, "devcontainer.json"),
				Service:           app,
			}}
			files, err := r.dockerComposeProjectFiles(parsed)
			require.NoError(t, err)
			helper := &compose.ComposeHelper{Version: testComposeVersion}
			project, err := r.loadComposeProject(t.Context(), helper, parsed, files)
			require.NoError(t, err)
			require.Equal(t, tc.project, project.Name)
			require.Equal(t, "local/"+tc.project+":dev", project.Services[app].Image)
		})
	}
}

func TestBaseEnvFiles(t *testing.T) {
	t.Run("collects config dir and workspace root .env", func(t *testing.T) {
		r, configDir := newResolveRunner(t)
		writeComposeFile(t, configDir, ".env", "COMPOSE_PROJECT_NAME=dc\n")
		writeComposeFile(t, r.localWorkspaceFolder, ".env", "OTHER=1\n")
		parsed := &config.SubstitutedConfig{Config: &config.DevContainerConfig{}}
		parsed.Config.Origin = filepath.Join(configDir, "devcontainer.json")

		got := r.baseEnvFiles(parsed)
		if len(got) != 2 {
			t.Fatalf("got %d env files, want 2: %v", len(got), got)
		}
		if got[0] != filepath.Join(configDir, ".env") {
			t.Errorf("first = %q, want config dir .env", got[0])
		}
		if got[1] != filepath.Join(r.localWorkspaceFolder, ".env") {
			t.Errorf("second = %q, want workspace root .env", got[1])
		}
	})

	t.Run("deduplicates when config dir is the workspace root", func(t *testing.T) {
		ws := t.TempDir()
		r := &runner{localWorkspaceFolder: ws, id: testRunnerID}
		writeComposeFile(t, ws, ".env", "OTHER=1\n")
		parsed := &config.SubstitutedConfig{Config: &config.DevContainerConfig{}}
		parsed.Config.Origin = filepath.Join(ws, ".devcontainer.json")

		got := r.baseEnvFiles(parsed)
		if len(got) != 1 {
			t.Fatalf("got %d env files, want 1 (deduped): %v", len(got), got)
		}
	})

	t.Run("skips missing files", func(t *testing.T) {
		r, configDir := newResolveRunner(t)
		parsed := &config.SubstitutedConfig{Config: &config.DevContainerConfig{}}
		parsed.Config.Origin = filepath.Join(configDir, "devcontainer.json")

		if got := r.baseEnvFiles(parsed); len(got) != 0 {
			t.Fatalf("got %d env files, want 0: %v", len(got), got)
		}
	})
}

func TestComposeDirEnvFiles(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "dockerfiles")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	composeA := writeComposeFile(t, sub, "docker-compose.yml", "services: {}\n")
	composeB := writeComposeFile(t, dir, "compose.dev.yml", "services: {}\n")
	writeComposeFile(t, sub, ".env", "COMPOSE_PROJECT_NAME=x\n")
	writeComposeFile(t, dir, ".env", "COMPOSE_PROJECT_NAME=y\n")

	got := composeDirEnvFiles([]string{composeA, composeB})
	if len(got) != 2 {
		t.Fatalf("got %d env files, want 2: %v", len(got), got)
	}
	if got[0] != filepath.Join(sub, ".env") {
		t.Errorf("first = %q, want dockerfiles/.env", got[0])
	}
	if got[1] != filepath.Join(dir, ".env") {
		t.Errorf("second = %q, want root .env", got[1])
	}
}

func TestAppendEnvFilesDeduplicates(t *testing.T) {
	const envA, envB, envC = "/a.env", "/b.env", "/c.env"
	base := []string{envA, envB}
	additional := []string{envB, envC, envA}
	got := appendEnvFiles(base, additional)
	want := []string{envA, envB, envC}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i, v := range want {
		if got[i] != v {
			t.Errorf("index %d = %q, want %q", i, got[i], v)
		}
	}
}
