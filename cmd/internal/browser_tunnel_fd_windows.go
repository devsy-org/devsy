//go:build windows

package cmdinternal

import "errors"

func requireInheritedListener(int, listenerLabel) error {
	return errors.New("inherited listeners are not supported on windows")
}
