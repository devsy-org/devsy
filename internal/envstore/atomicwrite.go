package envstore

import (
	"os"

	"github.com/devsy-org/devsy/internal/atomicfile"
)

// atomicWriteFile writes via a same-dir temp file then rename, so a crash
// mid-write cannot leave a truncated store file.
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	return atomicfile.WriteEnsureDir(path, data, perm, 0o700)
}
