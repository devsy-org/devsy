//go:build !windows

package docker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

type lease struct{ dir *os.File }

func acquireLease(dir string) (*lease, error) {
	return openLease(dir, syscall.LOCK_EX)
}

func probeLease(dir string) (*lease, error) {
	return openLease(dir, syscall.LOCK_SH)
}

func openLease(dir string, mode int) (*lease, error) {
	file, err := os.OpenFile(
		filepath.Clean(dir),
		syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("open egress socket directory: %w", err)
	}
	l := &lease{dir: file}
	if err := l.lock(dir, mode); err != nil {
		l.release()
		return nil, err
	}
	return l, nil
}

func (l *lease) lock(path string, mode int) error {
	err := syscall.Flock(int(l.dir.Fd()), mode|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return errLeaseHeld
	}
	if err != nil {
		return fmt.Errorf("lock egress socket directory: %w", err)
	}
	return l.checkPath(path)
}

func (l *lease) checkPath(path string) error {
	locked, err := l.dir.Stat()
	if err != nil {
		return fmt.Errorf("stat leased egress socket directory: %w", err)
	}
	// Another process could have removed the directory before we locked its inode.
	current, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat egress socket directory: %w", err)
	}
	if !os.SameFile(locked, current) {
		return errors.New("egress socket directory was replaced while acquiring lease")
	}
	return nil
}

func (l *lease) release() { _ = l.dir.Close() }
