//go:build windows

package inworkspace

import "errors"

func spawnSessionHost() error {
	return errors.New("sessions that survive a lost connection are not supported on Windows")
}

func verifyPrivateDir(_ string) error { return nil }
