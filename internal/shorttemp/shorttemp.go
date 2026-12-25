package shorttemp

import (
	"os"
	"runtime"
	"testing"
)

const longestShortDir = 24

func Use() (remove func()) {
	if runtime.GOOS == "windows" || len(os.TempDir()) <= longestShortDir {
		return func() {}
	}
	dir, err := os.MkdirTemp("/tmp", "dt")
	if err != nil {
		panic(err)
	}
	for _, name := range []string{"TMPDIR", "GOTMPDIR"} {
		if err := os.Setenv(name, dir); err != nil {
			panic(err)
		}
	}
	return func() { _ = os.RemoveAll(dir) }
}

func Run(m *testing.M) {
	remove := Use()
	code := m.Run()
	remove()
	os.Exit(code)
}
