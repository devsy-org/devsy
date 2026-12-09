package atomicfile

import (
	"fmt"
	"os"
	"path/filepath"
)

// PostCommitError reports a failure after the rename already replaced the
// target. The new content is on disk but its durability is not confirmed, so
// a caller that cares about the committed state can tell it from a write that
// changed nothing.
type PostCommitError struct{ Err error }

func (e *PostCommitError) Error() string { return e.Err.Error() }

func (e *PostCommitError) Unwrap() error { return e.Err }

// Write writes data to path atomically via a same-directory temporary file and
// rename, then fsyncs the parent directory on POSIX systems. A failure of that
// final sync is returned as a *PostCommitError, because the rename has
// already replaced path by then; every other error leaves path unchanged.
func Write(path string, data []byte, perm os.FileMode) error {
	if err := writeAndRename(path, data, perm); err != nil {
		return err
	}
	if err := SyncDir(filepath.Dir(path)); err != nil {
		return &PostCommitError{Err: fmt.Errorf("sync parent dir: %w", err)}
	}
	return nil
}

// WriteEnsureDir creates the parent directory if needed (with dirPerm), writes
// data to path atomically via a same-directory temporary file and rename, and
// best-effort fsyncs the parent directory.
func WriteEnsureDir(path string, data []byte, perm, dirPerm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("create parent dir: %w", err)
	}
	if err := writeAndRename(path, data, perm); err != nil {
		return err
	}
	_ = SyncDir(dir)
	return nil
}

func writeAndRename(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) } //nolint:gosec // temp file created in target dir

	if err := populateTempFile(tmp, data, perm); err != nil {
		cleanup()
		return err
	}
	//nolint:gosec // atomic replace within target directory
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return fmt.Errorf("rename temp file: %w", err)
	}
	return nil
}

func populateTempFile(tmp *os.File, data []byte, perm os.FileMode) error {
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	return nil
}
