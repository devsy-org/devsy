//go:build !windows

package docker

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// The temp directory is shared, so the default is per user and a directory
// someone else created there is refused.
func defaultLockDir() string {
	return filepath.Join(os.TempDir(), "devsy-pool-locks-"+strconv.Itoa(os.Geteuid()))
}

func trustedLink(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && (st.Uid == 0 || int(st.Uid) == os.Geteuid())
}

func ownedByCaller(info os.FileInfo) bool {
	return ownedByUID(info, os.Geteuid())
}

func ownedByUID(info os.FileInfo, uid int) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == uid
}
