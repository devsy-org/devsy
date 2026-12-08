//go:build !windows

package gateway

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

const dirMode = 0o700

// prepareDir creates dir as an owner-only directory. A symlink or a directory
// owned by someone else is rejected, and loose permissions are tightened.
func prepareDir(dir string) error {
	if err := os.MkdirAll(dir, dirMode); err != nil { //nolint:gosec // the gateway directory
		return err
	}
	info, err := os.Lstat(dir) //nolint:gosec // the gateway directory
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("gateway path is not a plain directory")
	}
	if err := checkOwner(info); err != nil {
		return err
	}
	if info.Mode().Perm() != dirMode {
		return os.Chmod(dir, dirMode) //nolint:gosec // the gateway directory
	}

	return nil
}

// secureFile verifies a private file is a regular file that belongs to this
// user and tightens its mode to 0600.
func secureFile(path string) error {
	info, err := lstatRegular(path)
	if err != nil {
		return err
	}
	if err := checkOwner(info); err != nil {
		return err
	}
	if info.Mode().Perm() != fileMode {
		return os.Chmod(path, fileMode)
	}

	return nil
}

func checkOwner(info os.FileInfo) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	if int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s is not owned by the current user", info.Name())
	}

	return nil
}

func openNoFollow(path string) (*os.File, error) {
	const flags = os.O_RDONLY | syscall.O_NOFOLLOW
	f, err := os.OpenFile(path, flags, 0) //nolint:gosec // inside the private gateway directory

	return f, err
}
