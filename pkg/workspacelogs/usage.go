package workspacelogs

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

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
		path := filepath.Join(s.root, "store-usage.json")
		data, err := os.ReadFile(path)
		switch {
		case err == nil:
			var u storeUsage
			if err = json.Unmarshal(data, &u); err != nil || u.Runs == nil {
				return fmt.Errorf("decode store usage: %w", errors.Join(err, ErrInvalidRecord))
			}
			s.usage = &u
		case errors.Is(err, os.ErrNotExist):
			if seed {
				u := &storeUsage{Runs: map[string]int64{}}
				runsDir := filepath.Join(s.root, runsDirName)
				_ = filepath.WalkDir(
					runsDir,
					func(path string, d fs.DirEntry, walkErr error) error {
						if walkErr != nil || !d.Type().IsRegular() {
							return nil
						}
						info, infoErr := d.Info()
						if infoErr != nil {
							return nil
						}
						u.Total += info.Size()
						rel, relErr := filepath.Rel(runsDir, path)
						if relErr == nil {
							if index := strings.IndexRune(rel, filepath.Separator); index >= 0 {
								u.Runs[rel[:index]] += info.Size()
							}
						}
						return nil
					},
				)
				s.usage = u
			}
		default:
			return fmt.Errorf("read store usage: %w", err)
		}
		defer func() { s.usage = nil }()
		if s.usage != nil {
			if err = os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		callErr := fn()
		if s.usage == nil || callErr != nil {
			return callErr
		}
		data, err = json.Marshal(s.usage)
		if err != nil {
			return errors.Join(callErr, err)
		}
		tmp, err := os.CreateTemp(s.root, "store-usage-*.tmp")
		if err != nil {
			return errors.Join(callErr, err)
		}
		_, writeErr := tmp.Write(data)
		closeErr := tmp.Close()
		if err = errors.Join(writeErr, closeErr); err == nil {
			err = os.Rename(tmp.Name(), path)
		}
		if err != nil {
			_ = os.Remove(tmp.Name())
			return errors.Join(callErr, fmt.Errorf("write store usage: %w", err))
		}
		return callErr
	})
}
