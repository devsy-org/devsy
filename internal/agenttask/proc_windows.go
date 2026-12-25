//go:build windows

package agenttask

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

var errUnsupported = errors.New("agent tasks run inside Linux workspaces")

func processStart(int) string { return "" }

func selfStart() string { return "alive" }

func detach(*exec.Cmd) {}

func ownGroup(*exec.Cmd) {}

func signalGroup(int, syscall.Signal) {}

func terminate(int) error { return errUnsupported }

func lockFileExclusive(*os.File) error { return nil }

var stopSignals = []os.Signal{os.Interrupt}

const (
	softSignal = syscall.SIGTERM
	hardSignal = syscall.SIGKILL
)
