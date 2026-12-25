package compare

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/devsy-org/devsy/internal/atomicfile"
	"github.com/devsy-org/devsy/internal/batch"
	"github.com/gofrs/flock"
)

const stateFile = "compare.json"

var ErrNotFound = errors.New("comparison not found")

type Store struct {
	Root string
}

type paths struct {
	dir      string
	checkout string
	log      string
	patch    string
}

func (s Store) LogPath(name string, candidate *Candidate) string {
	return s.candidatePaths(name, candidate).log
}

func (s Store) Load(name string) (*Comparison, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(s.dir(name), stateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("read comparison %s: %w", name, err)
	}
	c := &Comparison{}
	if err := json.Unmarshal(data, c); err != nil {
		return nil, fmt.Errorf("parse comparison %s: %w", name, err)
	}
	return c, nil
}

func (s Store) Save(c *Comparison) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("encode comparison %s: %w", c.Name, err)
	}
	path := filepath.Join(s.dir(c.Name), stateFile)
	if err := atomicfile.WriteEnsureDir(path, data, batch.FilePerm, batch.DirPerm); err != nil {
		return fmt.Errorf("save comparison %s: %w", c.Name, err)
	}
	return nil
}

func (s Store) List() ([]*Comparison, error) {
	entries, err := os.ReadDir(s.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list comparisons: %w", err)
	}
	var all []*Comparison
	for _, entry := range entries {
		c, err := s.Load(entry.Name())
		if err != nil {
			continue
		}
		all = append(all, c)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Created.Before(all[j].Created) })
	return all, nil
}

func (s Store) Lock(name string) (func(), error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.Root, batch.DirPerm); err != nil {
		return nil, fmt.Errorf("create comparison directory: %w", err)
	}
	lock := flock.New(filepath.Join(s.Root, name+".lock"))
	locked, err := lock.TryLock()
	if err != nil {
		return nil, fmt.Errorf("lock comparison %s: %w", name, err)
	}
	if !locked {
		return nil, fmt.Errorf("%w: %s", ErrInUse, name)
	}
	return func() { _ = lock.Unlock() }, nil
}

var ErrInUse = errors.New("comparison is in use by another process")

func (s Store) Remove(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if err := os.RemoveAll(s.dir(name)); err != nil {
		return fmt.Errorf("remove comparison %s: %w", name, err)
	}
	_ = os.Remove(filepath.Join(s.Root, name+".lock"))
	_ = os.Remove(filepath.Join(s.Root, name+".run.log"))
	return nil
}

func (s Store) dir(name string) string {
	return filepath.Join(s.Root, name)
}

func (s Store) source(name string) string {
	return filepath.Join(s.dir(name), "source.git")
}

func (s Store) candidatePaths(name string, candidate *Candidate) paths {
	dir := filepath.Join(s.dir(name), "candidates", candidate.ID)
	return paths{
		dir:      dir,
		checkout: filepath.Join(dir, "checkout"),
		log:      filepath.Join(dir, "run.log"),
		patch:    filepath.Join(dir, "change.patch"),
	}
}
