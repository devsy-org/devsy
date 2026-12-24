//go:build !windows

package local

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/internal/daemonsocket"
)

func GetSocketPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".devsy", socketSuffix)
}

func Dial() (net.Conn, error) {
	return net.DialTimeout("unix", GetSocketPath(), 2*time.Second)
}

func listen(addr string) (net.Listener, error) {
	if !filepath.IsAbs(addr) {
		return nil, errors.New("no home directory for the daemon socket")
	}
	return daemonsocket.ListenUnix(addr, 0o600)
}
