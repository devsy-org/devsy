package feature

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// WriteStagedFile writes a generated file into a staged feature directory.
// Feature folders are copied with their symlinks intact, so the destination may
// already exist as a link. A link or regular file is removed and the file is
// created exclusively, so the write can never follow a link out of the staging
// directory. Any other existing entry is refused.
func WriteStagedFile(path string, data []byte, perm os.FileMode) error {
	if err := clearStagedDestination(path); err != nil {
		return err
	}

	out, err := os.OpenFile( //nolint:gosec // staging path built by caller
		path,
		os.O_WRONLY|os.O_CREATE|os.O_EXCL,
		perm,
	)
	if err != nil {
		return err
	}
	if _, err := out.Write(data); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func clearStagedDestination(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 && !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to replace non-file staging destination %s", path)
	}
	return os.Remove(path)
}
