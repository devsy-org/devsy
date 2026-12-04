package secrets

import "github.com/devsy-org/devsy/internal/atomicfile"

// atomicWriteFile writes via a same-dir temp file then rename, so a crash
// mid-write cannot leave a truncated store file.
// Files are created 0600: the store holds secrets.
func atomicWriteFile(path string, data []byte) error {
	return atomicfile.WriteEnsureDir(path, data, 0o600, 0o700)
}
