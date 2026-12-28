package compose

import (
	"os"

	composecli "github.com/compose-spec/compose-go/v2/cli"
	"gopkg.in/yaml.v3"
)

// ComposeProjectNameEnv is the environment/file variable Docker Compose uses
// to override the project name: https://docs.docker.com/compose/how-tos/project-name/
const ComposeProjectNameEnv = "COMPOSE_PROJECT_NAME"

func withFallbackProjectName(name string) composecli.ProjectOptionsFn {
	return func(options *composecli.ProjectOptions) error {
		if name == "" || options.Environment[ComposeProjectNameEnv] != "" {
			return nil
		}
		named, err := ComposeFilesDeclareName(options.ConfigPaths)
		if err != nil || named {
			return err
		}
		return composecli.WithName(name)(options)
	}
}

// composeNameFile is the subset of a compose file relevant to name detection.
type composeNameFile struct {
	Name string `yaml:"name"`
}

func ComposeFilesDeclareName(composeFiles []string) (bool, error) {
	for _, file := range composeFiles {
		// #nosec G304 -- file paths are resolved from the trusted devcontainer config.
		b, err := os.ReadFile(file)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return false, err
		}
		var parsed composeNameFile
		if err := yaml.Unmarshal(b, &parsed); err != nil {
			continue
		}
		if parsed.Name != "" {
			return true, nil
		}
	}
	return false, nil
}
