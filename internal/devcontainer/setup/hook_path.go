package setup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func (env lifecycleEnv) commandPath(args, command []string, currentUser string) (string, error) {
	if len(command) > 1 && env.remoteUser == currentUser {
		return hookLookPath(args[0], env.workspaceFolder, env.remoteEnv)
	}
	return exec.LookPath(args[0])
}

func hookLookPath(binary, dir string, env map[string]string) (string, error) {
	if strings.Contains(filepath.ToSlash(binary), "/") {
		if !filepath.IsAbs(binary) {
			binary = filepath.Join(dir, binary)
		}
		return exec.LookPath(binary)
	}
	path, ok := env["PATH"]
	if !ok {
		path = os.Getenv("PATH")
	}
	for _, entry := range filepath.SplitList(path) {
		if !filepath.IsAbs(entry) {
			entry = filepath.Join(dir, entry)
		}
		candidate := filepath.Join(entry, binary)
		if found, err := exec.LookPath(candidate); err == nil {
			return found, nil
		}
	}
	return "", &exec.Error{Name: binary, Err: exec.ErrNotFound}
}
