//go:build windows

package atomicfile

// SyncDir is a no-op on Windows; see syncdir_unix.go for the POSIX rationale.
func SyncDir(_ string) error {
	return nil
}
