package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func hasLine(content, want string) bool {
	for line := range strings.SplitSeq(content, "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}

func ExcludeFromGit(folder, relPath string) error {
	excludePath := filepath.Join(folder, ".git", "info", "exclude")
	if _, err := os.Stat(filepath.Dir(excludePath)); err != nil {
		return nil
	}
	// #nosec G304 -- path is under the workspace .git dir
	existing, err := os.ReadFile(excludePath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	entry := "/" + filepath.ToSlash(relPath)
	if hasLine(string(existing), entry) {
		return nil
	}
	// #nosec G304 -- path is under the workspace .git dir
	f, err := os.OpenFile(excludePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if len(existing) > 0 && !strings.HasSuffix(string(existing), "\n") {
		entry = "\n" + entry
	}
	_, err = fmt.Fprintf(f, "%s\n", entry)
	return err
}
