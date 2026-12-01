//go:build windows

package cmdinternal

// Inherited listeners are unix only; there is no fd to inspect here.
func requireSocketFD(int) error { return nil }
