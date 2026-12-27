package trust

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/git"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/gofrs/flock"
)

const (
	Ask     = "ask"
	Granted = "granted"
	Always  = "always"
)

const fileName = "trusted-sources.json"

type UntrustedError struct {
	Settings []string
}

func (e *UntrustedError) Error() string {
	return "this repository is not trusted, and it wants to " + strings.Join(e.Settings, "; ")
}

func Key(source provider.WorkspaceSource) string {
	switch {
	case source.LocalFolder != "":
		return folderKey(source.LocalFolder)
	case source.GitRepository != "":
		key := repositoryKey(source.GitRepository)
		if source.GitPRReference != "" {
			key += "@" + source.GitPRReference
		}
		return key
	case source.Image != "":
		return "image:" + source.Image
	case source.Container != "":
		return "container:" + source.Container
	case source.Snapshot != "":
		return "snapshot:" + source.Snapshot
	default:
		return ""
	}
}

func KeyFor(input string) string {
	for _, prefix := range []string{"image:", "container:", "snapshot:"} {
		if strings.HasPrefix(input, prefix) {
			return input
		}
	}
	input = strings.TrimPrefix(input, "local:")
	if info, err := os.Stat(input); err == nil && info.IsDir() {
		return folderKey(input)
	}
	parsed := git.NormalizeRepository(withoutCredentials(input))
	return Key(provider.WorkspaceSource{
		GitRepository:  parsed.Repository,
		GitPRReference: parsed.PR,
	})
}

func folderKey(folder string) string {
	if absolute, err := filepath.Abs(folder); err == nil {
		folder = absolute
	}
	if resolved, err := filepath.EvalSymlinks(folder); err == nil {
		folder = resolved
	}
	return folder
}

func withoutCredentials(input string) string {
	parsed, err := url.Parse(input)
	if err != nil || parsed.User == nil || !strings.HasPrefix(parsed.Scheme, "http") {
		return input
	}
	parsed.User = nil
	return parsed.String()
}

func repositoryKey(repository string) string {
	if parsed, err := url.Parse(repository); err == nil && parsed.Host != "" {
		if parsed.Scheme == "http" || parsed.Scheme == "https" {
			parsed.User = nil
		} else if parsed.User != nil {
			parsed.User = url.User(parsed.User.Username())
		}
		parsed.Host = strings.ToLower(parsed.Host)
		repository = parsed.String()
	}
	return strings.TrimSuffix(strings.TrimSuffix(repository, "/"), ".git")
}

type contents struct {
	Sources          []string `json:"sources"`
	Blocked          []string `json:"blocked,omitempty"`
	ImportedExisting bool     `json:"importedExisting,omitempty"`
	Explicit         []string `json:"explicit,omitempty"`
}

type Store struct {
	path string
}

func Open() (*Store, error) {
	dir, err := config.GetConfigDir()
	if err != nil {
		return nil, fmt.Errorf("find config directory: %w", err)
	}
	return &Store{path: filepath.Join(dir, fileName)}, nil
}

func (s *Store) List() ([]string, error) {
	current, err := s.update(nil)
	return current.Sources, err
}

func (s *Store) Contains(key string) (bool, error) {
	sources, err := s.List()
	return key != "" && slices.Contains(sources, key), err
}

func (s *Store) Add(key string) error {
	if key == "" {
		return errors.New("this source cannot be trusted by name")
	}
	_, err := s.update(func(current *contents) {
		current.Sources = append(current.Sources, key)
		current.Blocked = without(current.Blocked, key)
	})
	return err
}

func (s *Store) ContainsExplicit(key string) (bool, error) {
	current, err := s.read()
	return key != "" && slices.Contains(current.Sources, key) &&
		slices.Contains(current.Explicit, key), err
}

func (s *Store) AddExplicit(key string) error {
	if key == "" {
		return errors.New("this source cannot be trusted by name")
	}
	_, err := s.update(func(current *contents) {
		current.Sources = append(current.Sources, key)
		current.Explicit = append(current.Explicit, key)
		current.Blocked = without(current.Blocked, key)
	})
	return err
}

func (s *Store) Block(key string) error {
	_, err := s.update(func(current *contents) {
		current.Sources = without(current.Sources, key)
		current.Explicit = without(current.Explicit, key)
		current.Blocked = append(current.Blocked, key)
	})
	return err
}

func (s *Store) Remove(key string) (bool, error) {
	removed := false
	_, err := s.update(func(current *contents) {
		if removed = slices.Contains(current.Sources, key); removed {
			current.Sources = without(current.Sources, key)
			current.Explicit = without(current.Explicit, key)
			current.Blocked = append(current.Blocked, key)
		}
	})
	return removed, err
}

func without(list []string, key string) []string {
	return slices.DeleteFunc(list, func(entry string) bool { return entry == key })
}

func (s *Store) update(change func(*contents)) (contents, error) {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return contents{}, fmt.Errorf("create config directory: %w", err)
	}
	lock := flock.New(s.path + ".lock")
	if err := lock.Lock(); err != nil {
		return contents{}, fmt.Errorf("lock trusted sources: %w", err)
	}
	defer func() { _ = lock.Unlock() }()

	current, err := s.read()
	if err != nil {
		return contents{}, err
	}
	before := contents{
		Sources:          slices.Clone(current.Sources),
		Blocked:          slices.Clone(current.Blocked),
		ImportedExisting: current.ImportedExisting,
		Explicit:         slices.Clone(current.Explicit),
	}
	current.importExisting()
	if change != nil {
		change(&current)
	}
	current.Sources = sortedSet(current.Sources)
	current.Blocked = sortedSet(current.Blocked)
	current.Explicit = sortedSet(current.Explicit)
	if same(before, current) {
		return current, nil
	}
	return current, s.write(current)
}

func (c *contents) importExisting() {
	if c.ImportedExisting {
		return
	}
	for _, key := range startedSources() {
		if !slices.Contains(c.Blocked, key) {
			c.Sources = append(c.Sources, key)
		}
	}
	c.ImportedExisting = true
}

func same(a, b contents) bool {
	return a.ImportedExisting == b.ImportedExisting &&
		slices.Equal(a.Sources, b.Sources) && slices.Equal(a.Blocked, b.Blocked) &&
		slices.Equal(a.Explicit, b.Explicit)
}

func sortedSet(list []string) []string {
	slices.Sort(list)
	return slices.Compact(list)
}

func (s *Store) read() (contents, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return contents{}, nil
	}
	if err != nil {
		return contents{}, fmt.Errorf("read trusted sources: %w", err)
	}
	var current contents
	if err := json.Unmarshal(data, &current); err != nil {
		return contents{}, fmt.Errorf("parse %s: %w", s.path, err)
	}
	return current, nil
}

func (s *Store) write(current contents) error {
	data, err := json.MarshalIndent(current, "", "  ")
	if err != nil {
		return err
	}
	temporary := s.path + ".tmp"
	if err := os.WriteFile(temporary, data, 0o600); err != nil {
		return fmt.Errorf("write trusted sources: %w", err)
	}
	return os.Rename(temporary, s.path)
}

func startedSources() []string {
	devsyConfig, err := config.LoadConfig("", "")
	if err != nil {
		return nil
	}
	var sources []string
	for contextName := range devsyConfig.Contexts {
		sources = append(sources, startedSourcesIn(contextName)...)
	}
	return sources
}

func startedSourcesIn(contextName string) []string {
	dir, err := provider.GetWorkspacesDir(contextName)
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var sources []string
	for _, entry := range entries {
		result, err := provider.LoadWorkspaceResult(contextName, entry.Name())
		if err != nil || result == nil || result.Err() != nil {
			continue
		}
		workspace, err := provider.LoadWorkspaceConfig(contextName, entry.Name())
		if err != nil {
			continue
		}
		if key := Key(workspace.Source); key != "" {
			sources = append(sources, key)
		}
	}
	return sources
}

func Mode(requested, setting string, source provider.WorkspaceSource) string {
	if requested == Granted {
		return ""
	}
	trusted, blocked := lookup(Key(source))
	switch {
	case trusted:
		return ""
	case !blocked && requested != Ask && setting == Always:
		return ""
	default:
		return Ask
	}
}

func lookup(key string) (trusted, blocked bool) {
	store, err := Open()
	if err != nil {
		return false, true
	}
	current, err := store.update(nil)
	if err != nil {
		return false, true
	}
	return key != "" && slices.Contains(current.Sources, key), slices.Contains(current.Blocked, key)
}
