package devpodimport

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/devsy-org/devsy/internal/homedir"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"sigs.k8s.io/yaml"
)

const (
	envHome   = "DEVPOD_HOME"
	envConfig = "DEVPOD_CONFIG"
	homeName  = ".devpod"
)

var ErrNotFound = errors.New("no DevPod setup found")

type installation struct {
	home   string
	config *config.Config
}

type devpodProvider struct {
	Name    string                  `json:"name"`
	Version string                  `json:"version"`
	Source  provider.ProviderSource `json:"source"`
}

type devpodWorkspace struct {
	ID               string                   `json:"id"`
	Source           provider.WorkspaceSource `json:"source"`
	DevContainerPath string                   `json:"devContainerPath"`
	DevImage         string                   `json:"devContainerImage"`
	Provider         namedReference           `json:"provider"`
	Machine          machineReference         `json:"machine"`
	IDE              namedReference           `json:"ide"`
	Pro              *namedReference          `json:"pro"`
}

type namedReference struct {
	Name string `json:"name"`
}

type machineReference struct {
	ID string `json:"machineId"`
}

func Home(override string) (string, error) {
	if override != "" {
		return filepath.Abs(homedir.ExpandTilde(override))
	}
	if env := os.Getenv(envHome); env != "" {
		return filepath.Abs(env)
	}
	home, err := homedir.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, homeName), nil
}

func load(home string) (*installation, error) {
	file := os.Getenv(envConfig)
	if file == "" {
		file = filepath.Join(home, "config.yaml")
	}
	data, err := os.ReadFile(filepath.Clean(file)) //nolint:gosec // user-chosen path
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s does not exist", ErrNotFound, file)
	}
	if err != nil {
		return nil, fmt.Errorf("read DevPod config: %w", err)
	}
	cfg := &config.Config{}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse DevPod config %s: %w", file, err)
	}
	return &installation{home: home, config: cfg}, nil
}

func (i *installation) contextNames() []string {
	names := make([]string, 0, len(i.config.Contexts))
	for name := range i.config.Contexts {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

type records[T any] struct {
	found      map[string]*T
	unreadable []string
}

func readRecords[T any](home, contextName, kind, file string) (records[T], error) {
	read := records[T]{found: map[string]*T{}}
	if err := config.ValidatePathElement(contextName); err != nil {
		return read, fmt.Errorf("DevPod context name: %w", err)
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return read, fmt.Errorf("open DevPod home: %w", err)
	}
	defer func() { _ = root.Close() }()
	dir := path.Join("contexts", contextName, kind)
	names, err := subdirectories(root, dir)
	if err != nil {
		return read, fmt.Errorf("read %s: %w", dir, err)
	}
	for _, name := range names {
		record, err := readRecord[T](root, path.Join(dir, name, file))
		if err != nil {
			read.unreadable = append(read.unreadable, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		read.found[name] = record
	}
	return read, nil
}

func subdirectories(root *os.Root, dir string) ([]string, error) {
	entries, err := fs.ReadDir(root.FS(), dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

func readRecord[T any](root *os.Root, file string) (*T, error) {
	data, err := root.ReadFile(file)
	if err != nil {
		return nil, err
	}
	record := new(T)
	return record, json.Unmarshal(data, record)
}
