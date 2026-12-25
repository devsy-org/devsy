package agenttask

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	MaxIdleHold = 12 * time.Hour

	heartbeatFile     = "heartbeat"
	heartbeatInterval = 10 * time.Second
	heartbeatFresh    = 45 * time.Second
	tasksFolder       = "devsy-agent-tasks"
	maxScannedTasks   = 64
	maxStateBytes     = 1 << 20
)

func (s Store) beat(ctx context.Context, name string) func() {
	path := filepath.Join(s.taskDir(name), heartbeatFile)
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	touch := func() {
		now := time.Now()
		if err := os.Chtimes(path, now, now); err != nil {
			_ = os.WriteFile(path, nil, fileMode)
		}
	}
	touch()
	go func() {
		defer close(done)
		ticker := time.NewTicker(heartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				touch()
			}
		}
	}()
	return func() {
		cancel()
		<-done
		_ = os.Remove(path)
	}
}

func WorkingSince(contentFolder string, now time.Time) time.Time {
	if contentFolder == "" {
		return time.Time{}
	}
	root := filepath.Join(contentFolder, ".git", tasksFolder)
	entries, err := os.ReadDir(root)
	if err != nil {
		return time.Time{}
	}
	latest := time.Time{}
	for i, entry := range entries {
		if i >= maxScannedTasks {
			break
		}
		if !entry.IsDir() || ValidName(entry.Name()) != nil {
			continue
		}
		if beat := taskBeat(filepath.Join(root, entry.Name()), now); beat.After(latest) {
			latest = beat
		}
	}
	return latest
}

func taskBeat(dir string, now time.Time) time.Time {
	info, err := os.Lstat(filepath.Join(dir, heartbeatFile))
	if err != nil || !info.Mode().IsRegular() {
		return time.Time{}
	}
	beat := info.ModTime()
	if beat.After(now) || now.Sub(beat) > heartbeatFresh {
		return time.Time{}
	}
	state, ok := readState(filepath.Join(dir, stateFile))
	if !ok || !state.Active() || now.Sub(state.Started) > MaxIdleHold {
		return time.Time{}
	}
	return beat
}

func readState(path string) (*State, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxStateBytes {
		return nil, false
	}
	f, err := os.Open(
		path,
	) // #nosec G304 -- a task's state file under the workspace's git directory
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxStateBytes))
	if err != nil {
		return nil, false
	}
	state := &State{}
	if json.Unmarshal(raw, state) != nil {
		return nil, false
	}
	return state, true
}
