//go:build windows

package docker

import (
	"os"
	"path/filepath"
)

func defaultLockDir() string {
	return filepath.Join(os.TempDir(), "devsy-pool-locks")
}

func ownedByCaller(os.FileInfo) bool { return true }

func ownedByUID(os.FileInfo, int) bool { return false }

func trustedLink(os.FileInfo) bool { return true }
