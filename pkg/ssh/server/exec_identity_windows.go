//go:build windows

package server

import (
	"errors"
	"os/exec"
	"os/user"
)

func prepareExecIdentity(_ *exec.Cmd, spec string) (bool, error) {
	_, handled, err := parseRequestedExecIdentity(spec)
	if err != nil || !handled {
		return handled, err
	}
	return true, errors.New("numeric execution identities are not supported on Windows")
}

func prepareWorkspaceExecIdentity(_ *exec.Cmd, spec string) (bool, error) {
	if spec == "" {
		return false, nil
	}
	return true, errors.New("execution identities are not supported on Windows")
}

func prepareExecIdentityForAccount(cmd *exec.Cmd, spec string, _ *user.User) (bool, error) {
	return prepareExecIdentity(cmd, spec)
}

type ExecCredentials struct {
	UID, GID     uint32
	Groups       []uint32
	MatchCurrent bool
}

func ResolveExecCredentials(_ string) (ExecCredentials, error) {
	return ExecCredentials{}, errors.New("execution identities are not supported on Windows")
}
