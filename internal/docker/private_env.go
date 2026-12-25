package docker

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/devsy-org/devsy/pkg/log"
)

const maxEnvFileLine = 60000

func (r *DockerHelper) PrivateEnvArgs(args []string) ([]string, func()) {
	keep := func() {}
	if !r.readsEnvFiles() {
		return args, keep
	}

	flags, lines := splitEnvArgs(args)
	if len(lines) == 0 {
		return args, keep
	}

	path, err := writeEnvFile(lines)
	if err != nil {
		log.Debugf("passing environment as arguments: %v", err)
		return args, keep
	}
	return append(flags, "--env-file", path), func() { _ = os.Remove(path) }
}

func (r *DockerHelper) readsEnvFiles() bool {
	name := strings.TrimSuffix(filepath.Base(r.DockerCommand), ".exe")
	switch name {
	case "docker", "podman", "nerdctl":
	default:
		return false
	}
	path, err := exec.LookPath(r.DockerCommand)
	return err != nil || !strings.HasPrefix(filepath.ToSlash(path), "/snap/")
}

func splitEnvArgs(args []string) (flags, lines []string) {
	values := map[string]string{}
	var names []string
	for i := 0; i < len(args); i++ {
		if args[i] != "-e" || i+1 == len(args) {
			flags = append(flags, args[i])
			continue
		}
		i++
		name, _, _ := strings.Cut(args[i], "=")
		if _, seen := values[name]; !seen {
			names = append(names, name)
		}
		values[name] = args[i]
	}
	for _, name := range names {
		if fitsEnvFile(name, values[name]) {
			lines = append(lines, values[name])
			continue
		}
		flags = append(flags, "-e", values[name])
	}
	return flags, lines
}

func fitsEnvFile(name, entry string) bool {
	return name != "" && name != entry &&
		!strings.HasPrefix(name, "#") &&
		!strings.ContainsFunc(name, unicode.IsSpace) &&
		!strings.ContainsAny(entry, "\r\n\x00") &&
		strings.TrimRightFunc(entry, unicode.IsSpace) == entry &&
		utf8.ValidString(entry) &&
		len(entry) < maxEnvFileLine
}

func writeEnvFile(lines []string) (string, error) {
	file, err := os.CreateTemp("", "devsy-env-*")
	if err != nil {
		return "", err
	}
	_, err = file.WriteString(strings.Join(lines, "\n") + "\n")
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}
