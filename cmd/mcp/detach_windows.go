//go:build windows

package mcp

import "os/exec"

func detach(_ *exec.Cmd) {}
