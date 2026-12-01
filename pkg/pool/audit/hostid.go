package audit

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/oklog/ulid/v2"
)

const (
	hostIDPrefix       = "h_"
	hostIDLockSuffix   = ".lock"
	maxHostIDFileBytes = 128

	// hostIDTempPattern names the file a publish stages. Only the call that
	// created it removes it: a directory sweep could not tell it from a file
	// the caller put there.
	hostIDTempPattern = ".host-id-*"
)

// renameFunc is os.Rename, replaceable so tests can see where a publish
// stages its file.
var renameFunc = os.Rename

var (
	hostIDPattern = regexp.MustCompile(`^h_[0-9A-HJKMNP-TV-Z]{26}$`)
	// hostIDPartialPattern matches the empty string or a cut-short prefix of
	// a host ID, the shapes a crash can leave behind. A ULID starts with 0-7.
	hostIDPartialPattern = regexp.MustCompile(`^(h(_([0-7][0-9A-HJKMNP-TV-Z]{0,24})?)?)?$`)

	errHostIDPartial      = errors.New("host id file is empty or partial")
	errReservedHostIDName = errors.New("host id file name is reserved for locks")
	errHostIDNotAFile     = errors.New("host id path must name a file")
)

// checkHostIDName refuses a name ending in the lock suffix. Another path's
// lock file has that name, and publishing renames over the path, which would
// give later callers a new lock inode while an earlier caller still holds the
// old one. The comparison folds case because the file system may.
func checkHostIDName(path string) error {
	if strings.HasSuffix(strings.ToLower(filepath.Base(path)), hostIDLockSuffix) {
		return fmt.Errorf("%w: %s", errReservedHostIDName, filepath.Base(path))
	}
	return nil
}

// NewID returns a new ULID string, the dedupe key of a record. The random part
// comes from crypto/rand, which does not return an error on supported Go
// versions, so MustNew cannot panic here.
func NewID() string {
	return ulid.MustNew(ulid.Timestamp(time.Now()), rand.Reader).String()
}

// LoadOrCreateHostID returns the local host ID stored at path, minting
// h_<ULID> on first use. A file that is empty or holds only the start of a
// host ID, left by a crash, is replaced with a fresh ID. Any other content is
// an error: a real ID is never replaced, so earlier records keep correlating.
// Callers in separate processes agree on one ID through a lock next to path.
// The directory must pass the same owner and mode check as the audit
// directory, and the file must be a regular file, not a link. A name ending
// in .lock is refused because it is the name of a lock file. An empty path
// and one ending in a separator, "." or "..", are refused. The path is
// cleaned once, so a ".." resolves by its text, not through a symlink, and
// every check and write names the same file.
func LoadOrCreateHostID(path string) (string, error) {
	id, _, err := loadOrCreateHostID(path)
	// Hook for the repair audit record: write it when the ID was repaired,
	// once the shared audit contract defines the event.
	return id, err
}

func loadOrCreateHostID(path string) (id string, repaired bool, err error) {
	path, err = cleanHostIDPath(path)
	if err != nil {
		return "", false, err
	}
	if err := checkHostIDTarget(path); err != nil {
		return "", false, err
	}
	lock, err := newFlock(path + hostIDLockSuffix)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = lock.Close() }()
	if err := acquire(lock, defaultLockWait, false); err != nil {
		return "", false, err
	}
	return resolveHostID(path)
}

// cleanHostIDPath refuses a path that names no file, before a lock file can be
// created next to it: an empty one, one ending in a separator, or one whose
// last element is "." or "..", which Clean would fold into another name.
func cleanHostIDPath(path string) (string, error) {
	if path == "" || os.IsPathSeparator(path[len(path)-1]) || endsInDotElement(path) {
		return "", fmt.Errorf("%w: %q", errHostIDNotAFile, path)
	}
	return filepath.Clean(path), nil
}

func endsInDotElement(path string) bool {
	base := filepath.Base(path)
	return base == "." || base == ".."
}

func checkHostIDTarget(path string) error {
	if err := checkPlatform(); err != nil {
		return err
	}
	if err := checkHostIDName(path); err != nil {
		return err
	}
	return checkDirMode(filepath.Dir(path))
}

// resolveHostID reads the ID at path or publishes a new one. The caller holds
// the lock.
func resolveHostID(path string) (id string, repaired bool, err error) {
	id, err = readHostID(path)
	switch {
	case err == nil:
		// An earlier call may have renamed the file and failed to sync.
		if err := syncDirFunc(filepath.Dir(path)); err != nil {
			return "", false, fmt.Errorf("sync host id directory: %w", err)
		}
		return id, false, nil
	case errors.Is(err, fs.ErrNotExist):
		id, err = publishHostID(path)
		return id, false, err
	case errors.Is(err, errHostIDPartial):
		id, err = publishHostID(path)
		return id, err == nil, err
	}
	return "", false, err
}

func readHostID(path string) (string, error) {
	if err := checkRegular(path); err != nil {
		return "", err
	}
	f, err := openFile(path, os.O_RDONLY, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	if _, err := statRegular(f); err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxHostIDFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("read host id file: %w", err)
	}
	if len(data) <= maxHostIDFileBytes {
		if id := strings.TrimSpace(string(data)); hostIDPattern.MatchString(id) {
			return id, nil
		}
		if hostIDPartialPattern.MatchString(strings.TrimFunc(string(data), isBlank)) {
			return "", errHostIDPartial
		}
	}
	return "", fmt.Errorf("host id file %s does not hold a host ID", path)
}

// publishHostID syncs the ID into a temporary file, renames it over path and
// syncs the directory, so a reader never sees a half-written file and the
// result survives a crash.
func publishHostID(path string) (string, error) {
	id := hostIDPrefix + NewID()
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, hostIDTempPattern)
	if err != nil {
		return "", fmt.Errorf("create host id file: %w", err)
	}
	published := false
	defer func() {
		if !published {
			_ = os.Remove(tmp.Name())
		}
	}()
	if err := writeSynced(tmp, id+"\n"); err != nil {
		return "", fmt.Errorf("write host id file: %w", err)
	}
	if err := renameFunc(tmp.Name(), path); err != nil {
		return "", fmt.Errorf("publish host id file: %w", err)
	}
	published = true
	if err := syncDirFunc(dir); err != nil {
		return "", fmt.Errorf("sync host id directory: %w", err)
	}
	return id, nil
}

func isBlank(r rune) bool { return r == 0 || unicode.IsSpace(r) }

func writeSynced(f *os.File, content string) error {
	_, err := f.WriteString(content)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
