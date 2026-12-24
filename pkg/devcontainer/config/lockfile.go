package config

import (
	"path/filepath"
	"strings"
)

func LockfilePath(configOrigin string) string {
	if configOrigin == "" || strings.Contains(configOrigin, "://") {
		return ""
	}
	name := "devcontainer-lock.json"
	if strings.HasPrefix(filepath.Base(configOrigin), ".") {
		name = ".devcontainer-lock.json"
	}
	return filepath.Join(filepath.Dir(configOrigin), name)
}
