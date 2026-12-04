//go:build linux || darwin || unix

package daemon

import (
	"fmt"
	"net"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/internal/daemonsocket"
	"github.com/devsy-org/devsy/pkg/config"
)

func GetSocketAddr(providerName string) string {
	return filepath.Join("/tmp", fmt.Sprintf(config.BinaryName+"-%s.sock", providerName))
}

func Dial(addr string) (net.Conn, error) {
	return net.DialTimeout("unix", addr, 2*time.Second)
}

func listen(addr string) (net.Listener, error) {
	return daemonsocket.ListenUnix(addr, 0o600)
}
