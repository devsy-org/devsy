//go:build !windows

package main

import (
	"errors"
	"runtime"
)

func newSentinelHost() (sentinelHost, error) {
	return nil, errors.New("the podman sentinel is only supported on Windows, not " + runtime.GOOS)
}
