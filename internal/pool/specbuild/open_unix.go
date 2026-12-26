//go:build unix

package specbuild

import "syscall"

const documentOpenFlags = syscall.O_NONBLOCK | syscall.O_NOCTTY
