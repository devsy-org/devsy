//go:build windows

package cmdinternal

import "errors"

func requireSocketFD(int) error {
	return errors.New("inherited listeners are not supported on windows")
}
