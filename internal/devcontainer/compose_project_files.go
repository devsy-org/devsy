package devcontainer

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/joho/godotenv"
)

type composeProjectFiles struct {
	composeFiles      []string
	envFiles          []string
	composeGlobalArgs []string
}

func (r *runner) dockerComposeProjectFiles(
	parsedConfig *config.SubstitutedConfig,
) (composeProjectFiles, error) {
	// baseEnvFiles are needed to resolve $COMPOSE_FILE and COMPOSE_PROJECT_NAME
	// before the compose files themselves are known.
	baseEnvFiles := r.baseEnvFiles(parsedConfig)

	composeFiles, err := r.getDockerComposeFilePaths(parsedConfig, baseEnvFiles)
	if err != nil {
		return composeProjectFiles{}, fmt.Errorf("get docker compose file paths: %w", err)
	}

	// Colocated with the compose files, so only known once they are resolved;
	// they cannot drive $COMPOSE_FILE but can still set COMPOSE_PROJECT_NAME.
	envFiles := appendEnvFiles(baseEnvFiles, composeDirEnvFiles(composeFiles))

	var args []string
	for _, configFile := range composeFiles {
		args = append(args, "-f", configFile)
	}

	for _, envFile := range envFiles {
		args = append(args, "--env-file", envFile)
	}

	return composeProjectFiles{
		composeFiles:      composeFiles,
		envFiles:          envFiles,
		composeGlobalArgs: args,
	}, nil
}

func (r *runner) getDockerComposeFilePaths(
	parsedConfig *config.SubstitutedConfig,
	envFiles []string,
) ([]string, error) {
	// Prefer docker compose files declared in the devcontainer config.
	if len(parsedConfig.Config.DockerComposeFile) > 0 {
		return absoluteComposeFiles(
			filepath.Dir(parsedConfig.Config.Origin),
			parsedConfig.Config.DockerComposeFile,
		), nil
	}

	// Otherwise fall back to $COMPOSE_FILE from the environment or .env files.
	envComposeFile, err := composeFileFromEnv(envFiles)
	if err != nil {
		return nil, err
	}
	if envComposeFile != "" {
		return filepath.SplitList(envComposeFile), nil
	}

	return nil, nil
}

// absoluteComposeFiles resolves each compose file path against configFileDir
// unless it is already absolute.
func absoluteComposeFiles(configFileDir string, composeFiles []string) []string {
	resolved := make([]string, 0, len(composeFiles))
	for _, composeFile := range composeFiles {
		absPath := composeFile
		if !filepath.IsAbs(composeFile) {
			absPath = filepath.Join(configFileDir, composeFile)
		}
		resolved = append(resolved, absPath)
	}
	return resolved
}

// composeFileFromEnv returns the $COMPOSE_FILE value, preferring the process
// environment and falling back to the first .env file that defines it.
func composeFileFromEnv(envFiles []string) (string, error) {
	if envComposeFile := os.Getenv("COMPOSE_FILE"); envComposeFile != "" {
		return envComposeFile, nil
	}

	for _, envFile := range envFiles {
		env, err := godotenv.Read(envFile)
		if err != nil {
			return "", err
		}
		if env["COMPOSE_FILE"] != "" {
			return env["COMPOSE_FILE"], nil
		}
	}

	return "", nil
}

// baseEnvFiles collects the .env files that exist before the compose files are
// resolved: the devcontainer config directory's .env (e.g.
// .devcontainer/.env) and the workspace root .env. They feed both
// $COMPOSE_FILE resolution and COMPOSE_PROJECT_NAME.
func (r *runner) baseEnvFiles(parsedConfig *config.SubstitutedConfig) []string {
	var envFiles []string
	if parsedConfig != nil && parsedConfig.Config != nil && parsedConfig.Config.Origin != "" {
		envFiles = appendExistingEnvFile(
			envFiles,
			filepath.Join(filepath.Dir(parsedConfig.Config.Origin), ".env"),
		)
	}
	envFiles = appendExistingEnvFile(envFiles, filepath.Join(r.localWorkspaceFolder, ".env"))
	return envFiles
}

// composeDirEnvFiles returns the .env file colocated with each compose file's
// directory. These are added after the compose files are resolved so they can
// contribute COMPOSE_PROJECT_NAME (they cannot drive $COMPOSE_FILE, which is
// resolved earlier).
func composeDirEnvFiles(composeFiles []string) []string {
	var envFiles []string
	for _, composeFile := range composeFiles {
		envFiles = appendExistingEnvFile(envFiles, filepath.Join(filepath.Dir(composeFile), ".env"))
	}
	return envFiles
}

// appendExistingEnvFile appends path to envFiles when it is a regular file that
// is not already in the list.
func appendExistingEnvFile(envFiles []string, path string) []string {
	if slices.Contains(envFiles, path) {
		return envFiles
	}
	envFileStat, err := os.Stat(path)
	if err == nil && envFileStat.Mode().IsRegular() {
		return append(envFiles, path)
	}
	return envFiles
}

// appendEnvFiles appends new files to base, skipping duplicates already present
// while preserving first-seen order.
func appendEnvFiles(base, additional []string) []string {
	seen := make(map[string]bool, len(base))
	for _, f := range base {
		seen[f] = true
	}
	out := make([]string, len(base))
	copy(out, base)
	for _, f := range additional {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}
