//go:build !windows

package local

import (
	"fmt"
	"net"
	"time"

	"github.com/devsy-org/devsy/internal/daemonsocket"
)

func GetSocketPath() string {
	return fmt.Sprintf("/tmp/%s", socketSuffix)
}

func Dial() (net.Conn, error) {
	return net.DialTimeout("unix", GetSocketPath(), 2*time.Second)
}

func listen(addr string) (net.Listener, error) {
	return daemonsocket.ListenUnix(addr, 0o666)
}
