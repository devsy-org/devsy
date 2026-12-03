package config

import (
	"os"

	"golang.org/x/sys/unix"
)

const passiveDirectoryFlags = passiveOpenFlags | unix.O_RDONLY | unix.O_DIRECTORY

func passiveLocalPath(path string) bool {
	mounts := passiveDarwinMounts()
	rootSeen := false
	for i := range mounts {
		mount := unix.ByteSliceToString(mounts[i].Mntonname[:])
		if passiveMountContains(mount, path) && !reviewedDarwinMount(&mounts[i]) {
			return false
		}
		rootSeen = rootSeen || mount == "/"
	}
	return rootSeen
}

func passiveDarwinMounts() []unix.Statfs_t {
	const maxMounts = 4096
	count, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil || count < 1 || count >= maxMounts {
		return nil
	}
	mounts := make([]unix.Statfs_t, count+1)
	total, err := unix.Getfsstat(mounts, unix.MNT_NOWAIT)
	if err != nil || total < 1 || total >= len(mounts) {
		return nil
	}
	return mounts[:total]
}

func passiveLocalMount(fd int) bool {
	var stat unix.Statfs_t
	return unix.Fstatfs(fd, &stat) == nil && reviewedDarwinMount(&stat)
}

func reviewedDarwinMount(stat *unix.Statfs_t) bool {
	if stat.Flags&unix.MNT_LOCAL == 0 {
		return false
	}
	switch unix.ByteSliceToString(stat.Fstypename[:]) {
	case "apfs", "hfs", "tmpfs":
		return true
	default:
		return false
	}
}

func openPassiveRegular(dir int, name string) (*os.File, error) {
	var named unix.Stat_t
	if err := unix.Fstatat(dir, name, &named, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return nil, passiveOpenError(err)
	}
	if !passiveRegularStat(&named) {
		return nil, errPassiveMetadata
	}
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|passiveOpenFlags, 0)
	if err != nil {
		return nil, errPassiveMetadata
	}
	return holdPassiveRegular(fd, named)
}
