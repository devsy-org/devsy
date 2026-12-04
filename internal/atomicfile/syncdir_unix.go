//go:build !windows

package atomicfile

import "os"

// SyncDir fsyncs a directory so a prior rename(2) into it survives a crash,
// not just becomes visible to concurrent readers.
func SyncDir(dir string) error {
	//nolint:gosec // dir is derived from a caller-provided storage path
	f, err := os.OpenFile(dir, os.O_RDONLY, os.ModePerm)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return f.Sync()
}
