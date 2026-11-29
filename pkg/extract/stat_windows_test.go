//go:build windows

package extract

import "os"

func linkCount(os.FileInfo) (uint64, bool) {
	return 0, false
}

func fileOwner(os.FileInfo) (uint32, uint32, bool) {
	return 0, 0, false
}
