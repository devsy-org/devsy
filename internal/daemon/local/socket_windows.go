//go:build windows

package local

import (
	"fmt"
	"net"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func GetSocketPath() string {
	return fmt.Sprintf("\\\\.\\pipe\\%s", socketSuffix)
}

func Dial() (net.Conn, error) {
	timeout := 2 * time.Second
	return winio.DialPipe(GetSocketPath(), &timeout)
}

func listen(addr string) (net.Listener, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("identify current user: %w", err)
	}
	return winio.ListenPipe(addr, &winio.PipeConfig{
		SecurityDescriptor: fmt.Sprintf("D:P(A;;GA;;;SY)(A;;GA;;;%s)", user.User.Sid),
	})
}
