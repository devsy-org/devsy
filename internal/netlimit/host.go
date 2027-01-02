package netlimit

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// hostFiles reads the file system of the computer Docker runs on.
type hostFiles interface {
	resolve(ctx context.Context, source string) (string, error)
	clean(source string) string
	parent(source string) string
	isAbs(source string) bool
	key(source string) string
	sockets(ctx context.Context) ([]string, error)
}

func filesOf(d Docker) hostFiles {
	if files, ok := d.(hostFiles); ok {
		return files
	}
	return localFiles{}
}

type localFiles struct{}

func (localFiles) resolve(_ context.Context, source string) (string, error) {
	return filepath.EvalSymlinks(source)
}

func (localFiles) clean(source string) string { return filepath.Clean(source) }

func (localFiles) parent(source string) string { return filepath.Dir(source) }

func (localFiles) isAbs(source string) bool { return filepath.IsAbs(source) }

func (localFiles) key(source string) string {
	clean := filepath.Clean(source)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func (localFiles) sockets(context.Context) ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return socketsOf(filepath.ToSlash(home), os.Getenv("DOCKER_HOST")), nil
}

// socketsOf lists the runtime sockets that depend on the account Docker runs for.
func socketsOf(home, dockerHost string) []string {
	var sockets []string
	if socket, found := strings.CutPrefix(dockerHost, "unix://"); found {
		sockets = append(sockets, path.Clean(socket))
	}
	if home != "" {
		sockets = append(sockets,
			path.Join(home, ".docker/run/docker.sock"),
			path.Join(home, ".docker/desktop/docker.sock"))
	}
	return sockets
}
