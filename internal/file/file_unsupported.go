//go:build windows

package file

func chown(_, _ string) error {
	return nil
}
