//go:build darwin || linux

package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const passiveOpenFlags = unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_NOCTTY

func openPassiveMetadata(root string, parts []string) (*os.File, error) {
	if !passiveLocalPath(filepath.Join(root, filepath.Join(parts...))) {
		return nil, errPassiveMetadata
	}
	dir, err := unix.Open(root, passiveDirectoryFlags, 0)
	if err != nil {
		return nil, passiveOpenError(err)
	}
	for _, component := range parts[:len(parts)-1] {
		next, err := nextPassiveDirectory(dir, component)
		_ = unix.Close(dir)
		if err != nil {
			return nil, err
		}
		dir = next
	}
	defer func() { _ = unix.Close(dir) }()
	if !passiveLocalMount(dir) {
		return nil, errPassiveMetadata
	}
	return openPassiveRegular(dir, parts[len(parts)-1])
}

func passiveOpenError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fs.ErrNotExist
	}
	return errPassiveMetadata
}

func passiveMountContains(mount, path string) bool {
	mount, path = passiveFoldPath(mount), passiveFoldPath(path)
	return path == mount || strings.HasPrefix(path, strings.TrimSuffix(mount, "/")+"/")
}

func passiveFoldPath(path string) string {
	return norm.NFC.String(cases.Fold().String(path))
}

func nextPassiveDirectory(parent int, name string) (int, error) {
	if !passiveLocalMount(parent) {
		return -1, errPassiveMetadata
	}
	next, err := unix.Openat(parent, name, passiveDirectoryFlags, 0)
	if err != nil {
		return -1, passiveOpenError(err)
	}
	return next, nil
}

func checkedPassiveRegular(fd int) (unix.Stat_t, error) {
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || !passiveRegularStat(&stat) || !passiveLocalMount(fd) {
		return unix.Stat_t{}, errPassiveMetadata
	}
	return stat, nil
}

func passiveRegularStat(stat *unix.Stat_t) bool {
	return stat.Mode&unix.S_IFMT == unix.S_IFREG && stat.Nlink == 1
}

func holdPassiveRegular(fd int, expected unix.Stat_t) (*os.File, error) {
	actual, err := checkedPassiveRegular(fd)
	if err != nil || expected.Dev != actual.Dev || expected.Ino != actual.Ino {
		_ = unix.Close(fd)
		return nil, errPassiveMetadata
	}
	return os.NewFile(uintptr(fd), "passive metadata"), nil
}
