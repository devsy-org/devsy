package batch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/devsy-org/devsy/internal/atomicfile"
	"github.com/gofrs/flock"
)

const (
	stateFile = "batch.json"
	lockFile  = "lock"
	dirPerm   = 0o700
	filePerm  = 0o600
)

var ErrNotFound = errors.New("batch not found")

type Store struct {
	Root string
}

type paths struct {
	dir      string
	bare     string
	checkout string
	log      string
	patch    string
}

func (s Store) LogPath(name string, repo *Repo) string {
	return s.repoPaths(name, repo).log
}

func (s Store) Load(name string) (*Batch, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(s.dir(name), stateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("read batch %s: %w", name, err)
	}
	b := &Batch{}
	if err := json.Unmarshal(data, b); err != nil {
		return nil, fmt.Errorf("parse batch %s: %w", name, err)
	}
	return b, nil
}

func (s Store) Save(b *Batch) error {
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return fmt.Errorf("encode batch %s: %w", b.Name, err)
	}
	path := filepath.Join(s.dir(b.Name), stateFile)
	if err := atomicfile.WriteEnsureDir(path, data, filePerm, dirPerm); err != nil {
		return fmt.Errorf("save batch %s: %w", b.Name, err)
	}
	return nil
}

func (s Store) List() ([]*Batch, error) {
	entries, err := os.ReadDir(s.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list batches: %w", err)
	}
	var batches []*Batch
	for _, entry := range entries {
		b, err := s.Load(entry.Name())
		if err != nil {
			continue
		}
		batches = append(batches, b)
	}
	sort.Slice(
		batches,
		func(i, j int) bool { return batches[i].Created.Before(batches[j].Created) },
	)
	return batches, nil
}

func (s Store) Lock(name string) (func(), error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.Root, dirPerm); err != nil {
		return nil, fmt.Errorf("create batch directory: %w", err)
	}
	lock := flock.New(filepath.Join(s.Root, name+"."+lockFile))
	locked, err := lock.TryLock()
	if err != nil {
		return nil, fmt.Errorf("lock batch %s: %w", name, err)
	}
	if !locked {
		return nil, fmt.Errorf("batch %s is in use by another process", name)
	}
	return func() { _ = lock.Unlock() }, nil
}

func (s Store) Remove(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if err := os.RemoveAll(s.dir(name)); err != nil {
		return fmt.Errorf("remove batch %s: %w", name, err)
	}
	return nil
}

func (s Store) dir(name string) string {
	return filepath.Join(s.Root, name)
}

func (s Store) repoPaths(name string, repo *Repo) paths {
	dir := filepath.Join(s.dir(name), "repos", repo.Slug)
	return paths{
		dir:      dir,
		bare:     filepath.Join(dir, "repo.git"),
		checkout: filepath.Join(dir, "checkout"),
		log:      filepath.Join(dir, "run.log"),
		patch:    filepath.Join(dir, "change.patch"),
	}
}
