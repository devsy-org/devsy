package provider

import (
	"os"

	"github.com/devsy-org/devsy/internal/atomicfile"
)

// WriteFileAtomic writes data to path via a temp file in the same directory
// and renames it into place. Readers see either the old or the new contents,
// never a truncated or half-written file.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	return atomicfile.Write(path, data, perm)
}
