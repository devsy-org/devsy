package config

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const (
	maxPassiveMetadata = 8 << 20
	maxPassivePath     = 4096
	maxPassiveParts    = 128
)

var errPassiveMetadata = errors.New("metadata is not a bounded local regular file")

// ReadPassiveMetadata reads from a pinned local regular file without following links.
// The path must be supplied by a read-only path manager or its caller.
func ReadPassiveMetadata(path string, limit int64) ([]byte, error) {
	if limit <= 0 || limit > maxPassiveMetadata {
		return nil, errPassiveMetadata
	}
	root, parts, err := passivePath(path)
	if err != nil {
		return nil, err
	}
	file, err := openPassiveMetadata(root, parts)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	return readPassiveFile(file, limit)
}

func passivePath(path string) (string, []string, error) {
	if !passivePathSpelling(path) {
		return "", nil, errPassiveMetadata
	}
	absolute, err := filepath.Abs(path)
	if err != nil || len(absolute) > maxPassivePath {
		return "", nil, errPassiveMetadata
	}
	volume := filepath.VolumeName(absolute)
	parts := strings.FieldsFunc(absolute[len(volume):], passiveSeparator)
	if len(parts) == 0 || len(parts) > maxPassiveParts {
		return "", nil, errPassiveMetadata
	}
	for _, part := range parts {
		if !filepath.IsLocal(part) {
			return "", nil, errPassiveMetadata
		}
	}
	return volume + string(filepath.Separator), parts, nil
}

func passivePathSpelling(path string) bool {
	if len(path) == 0 || len(path) > maxPassivePath || strings.ContainsRune(path, 0) {
		return false
	}
	if os.IsPathSeparator(path[len(path)-1]) || filepath.Base(path) == "." {
		return false
	}
	return !slices.Contains(strings.FieldsFunc(path, passiveSeparator), "..")
}

func passiveSeparator(r rune) bool {
	return r == '/' || (runtime.GOOS == "windows" && r == '\\')
}

func readPassiveFile(file *os.File, limit int64) ([]byte, error) {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errPassiveMetadata
	}
	return readPassiveBytes(file, limit)
}

func readPassiveBytes(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, errPassiveMetadata
	}
	if int64(len(data)) > limit {
		return nil, errPassiveMetadata
	}
	return data, nil
}

func passiveOpenError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fs.ErrNotExist
	}
	return errPassiveMetadata
}
