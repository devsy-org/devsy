package config

import (
	"bufio"
	"bytes"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const passiveDirectoryFlags = unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_DIRECTORY | unix.O_PATH

var mountPointEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

func passiveLocalPath(path string) bool {
	const mountInfo = "/proc/self/mountinfo"
	fd, err := unix.Open(mountInfo, passiveOpenFlags|unix.O_RDONLY, 0)
	if err != nil {
		return false
	}
	file := os.NewFile(uintptr(fd), mountInfo)
	defer func() { _ = file.Close() }()
	if !passiveProcFile(fd) {
		return false
	}
	const maxMountInfo = 1 << 20
	data, err := readPassiveBytes(file, maxMountInfo)
	return err == nil && reviewedMountPath(data, path)
}

func reviewedMountPath(data []byte, path string) bool {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	rootSeen := false
	for scanner.Scan() {
		mount, filesystem, ok := parsePassiveMount(scanner.Text())
		if !ok || passiveMountContains(mount, path) && !reviewedLinuxFilesystem(filesystem) {
			return false
		}
		rootSeen = rootSeen || mount == "/"
	}
	return rootSeen && scanner.Err() == nil
}

func parsePassiveMount(line string) (string, string, bool) {
	before, after, found := strings.Cut(line, " - ")
	if !found {
		return "", "", false
	}
	fields := strings.Fields(before)
	if len(fields) < 5 {
		return "", "", false
	}
	filesystem, _, found := strings.Cut(after, " ")
	return mountPointEscapes.Replace(fields[4]), filesystem, found
}

func reviewedLinuxFilesystem(name string) bool {
	switch name {
	case "ext2", "ext3", "ext4", "xfs", "btrfs", "tmpfs", "f2fs":
		return true
	default:
		return false
	}
}

func passiveLocalMount(fd int) bool {
	var stat unix.Statfs_t
	if unix.Fstatfs(fd, &stat) != nil {
		return false
	}
	// Refuse unknown, network, FUSE, and special kernel filesystems.
	switch stat.Type {
	case unix.EXT4_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC,
		unix.TMPFS_MAGIC, unix.F2FS_SUPER_MAGIC:
		return true
	default:
		return false
	}
}

func openPassiveRegular(dir int, name string) (*os.File, error) {
	// O_PATH pins a file without opening it for data, even for special files.
	handle, err := unix.Openat(dir, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, passiveOpenError(err)
	}
	defer func() { _ = unix.Close(handle) }()
	stat, err := checkedPassiveRegular(handle)
	if err != nil {
		return nil, err
	}
	fd, err := reopenPassiveDescriptor(handle)
	if err != nil {
		return nil, errPassiveMetadata
	}
	return holdPassiveRegular(fd, stat)
}

func reopenPassiveDescriptor(handle int) (int, error) {
	const descriptorDirectory = "/proc/self/fd"
	dir, err := unix.Open(descriptorDirectory, unix.O_DIRECTORY|unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	defer func() { _ = unix.Close(dir) }()
	if !passiveProcFile(dir) {
		return -1, errPassiveMetadata
	}
	return unix.Openat(
		dir,
		strconv.Itoa(handle),
		unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOCTTY,
		0,
	)
}

func passiveProcFile(fd int) bool {
	var stat unix.Statfs_t
	return unix.Fstatfs(fd, &stat) == nil && stat.Type == unix.PROC_SUPER_MAGIC
}
