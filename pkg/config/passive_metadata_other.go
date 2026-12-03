//go:build !darwin && !linux && !windows

package config

import "os"

func openPassiveMetadata(_ string, _ []string) (*os.File, error) {
	return nil, errPassiveMetadata
}
