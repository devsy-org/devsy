package workspacelogs

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const usageFileName = "store-usage.json"

// storeUsage is shared by processes through a file protected by store-append.lock.
type storeUsage struct {
	Total int64            `json:"total"`
	Runs  map[string]int64 `json:"runs"`
}

func (u *storeUsage) add(runID string, n int64) {
	u.Total += n
	u.Runs[runID] += n
}

func (s *Store) withStoreLock(seed bool, fn func() error) error {
	return withLock(filepath.Join(s.root, "store-append.lock"), func() error {
		s.usageMu.Lock()
		defer s.usageMu.Unlock()
		path := filepath.Join(s.root, usageFileName)
		if err := s.loadUsage(path, seed); err != nil {
			return err
		}
		defer func() { s.usage = nil }()
		if s.usage != nil {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if err := fn(); s.usage == nil || err != nil {
			return err
		}

		return s.saveUsage(path)
	})
}

// loadUsage reads the shared usage file. A missing file is rebuilt from disk
// only when seed is set; otherwise s.usage stays nil.
func (s *Store) loadUsage(path string, seed bool) error {
	data, err := os.ReadFile(path) //nolint:gosec // path is built from the store root
	switch {
	case err == nil:
		var u storeUsage
		if err = json.Unmarshal(data, &u); err != nil || u.Runs == nil {
			return fmt.Errorf("decode store usage: %w", errors.Join(err, ErrInvalidRecord))
		}
		s.usage = &u
	case errors.Is(err, os.ErrNotExist):
		if seed {
			s.usage = s.scanUsage()
		}
	default:
		return fmt.Errorf("read store usage: %w", err)
	}

	return nil
}

func (s *Store) scanUsage() *storeUsage {
	runsDir := filepath.Join(s.root, runsDirName)
	u := &storeUsage{Total: dirBytes(runsDir), Runs: map[string]int64{}}
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		return u
	}
	for _, e := range entries {
		if e.IsDir() {
			u.Runs[e.Name()] = dirBytes(filepath.Join(runsDir, e.Name()))
		}
	}

	return u
}

// saveUsage replaces the usage file atomically so a crash never leaves a
// partial file for the next process.
func (s *Store) saveUsage(path string) error {
	data, err := json.Marshal(s.usage)
	if err != nil {
		return fmt.Errorf("write store usage: %w", err)
	}
	tmp, err := os.CreateTemp(s.root, "store-usage-*.tmp")
	if err != nil {
		return fmt.Errorf("write store usage: %w", err)
	}
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if err = errors.Join(writeErr, closeErr); err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("write store usage: %w", err)
	}

	return nil
}
