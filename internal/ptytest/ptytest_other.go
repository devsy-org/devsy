//go:build !windows

package ptytest

import "github.com/devsy-org/devsy/internal/pty"

func newTestPTY(opts ...pty.Option) (pty.PTY, error) {
	return pty.New(opts...)
}
