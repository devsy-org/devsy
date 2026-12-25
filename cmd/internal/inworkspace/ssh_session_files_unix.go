//go:build !windows

package inworkspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/devsy-org/devsy/pkg/log"
)

type sessionFiles struct {
	base    string
	lock    *os.File
	waiting bool
}

func sessionBase(socketPath string) string {
	return strings.TrimSuffix(socketPath, sessionSocketSuffix)
}

func lockSessionFile(path string) (*os.File, bool) {
	//nolint:gosec // G304: path is inside the user's private session directory
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, sessionFileMode)
	if err != nil {
		return nil, false
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, false
	}
	return file, true
}

func claimSession(socketPath string) (*sessionFiles, error) {
	base := sessionBase(socketPath)
	lock, ok := lockSessionFile(base + sessionLockSuffix)
	if !ok {
		return nil, os.ErrExist
	}
	pid := []byte(strconv.Itoa(os.Getpid()))
	if err := os.WriteFile(base+sessionPIDSuffix, pid, sessionFileMode); err != nil {
		_ = lock.Close()
		return nil, err
	}
	return &sessionFiles{base: base, lock: lock}, nil
}

func (f *sessionFiles) noteWaiting(waitingFor time.Duration) {
	waiting := waitingFor > 0
	if waiting == f.waiting {
		return
	}
	if !waiting {
		err := os.Remove(f.base + sessionWaitingSuffix)
		f.waiting = err != nil && !errors.Is(err, fs.ErrNotExist)
		return
	}
	if err := os.WriteFile(f.base+sessionWaitingSuffix, nil, sessionFileMode); err != nil {
		log.Debugf("mark session as waiting: %v", err)
		return
	}
	f.waiting = true
	sweepSessions(filepath.Dir(f.base), sessionMaxWaiting())
}

func (f *sessionFiles) release() {
	removeSessionFiles(f.base)
	_ = f.lock.Close()
}

func removeSessionFiles(base string) {
	for _, suffix := range []string{
		sessionSocketSuffix, sessionPIDSuffix, sessionWaitingSuffix, sessionLockSuffix,
	} {
		_ = os.Remove(base + suffix)
	}
}

type waitingSession struct {
	base  string
	since time.Time
}

func sweepSessions(dir string, maxWaiting int) {
	locks, err := filepath.Glob(filepath.Join(dir, "*"+sessionLockSuffix))
	if err != nil {
		return
	}
	var waiting []waitingSession
	for _, lockPath := range locks {
		base := strings.TrimSuffix(lockPath, sessionLockSuffix)
		if lock, dead := lockSessionFile(lockPath); dead {
			removeSessionFiles(base)
			_ = lock.Close()
			continue
		}
		if info, err := os.Stat(base + sessionWaitingSuffix); err == nil {
			waiting = append(waiting, waitingSession{base: base, since: info.ModTime()})
		}
	}
	endOldestWaiting(waiting, maxWaiting)
}

func endOldestWaiting(waiting []waitingSession, maxWaiting int) {
	sort.Slice(waiting, func(i, j int) bool { return waiting[i].since.Before(waiting[j].since) })
	for len(waiting) > maxWaiting {
		endSession(waiting[0].base)
		waiting = waiting[1:]
	}
}

func endSession(base string) {
	//nolint:gosec // G304: path is inside the user's private session directory
	raw, err := os.ReadFile(base + sessionPIDSuffix)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		return
	}
	if lock, dead := lockSessionFile(base + sessionLockSuffix); dead {
		removeSessionFiles(base)
		_ = lock.Close()
		return
	}
	log.Debugf("ending waiting session %s to stay within the limit", filepath.Base(base))
	_ = syscall.Kill(pid, syscall.SIGUSR1)
}
