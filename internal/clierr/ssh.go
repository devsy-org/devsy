package clierr

import (
	"context"
	"errors"
	"strings"

	"golang.org/x/crypto/ssh/knownhosts"
)

const (
	CodeSSHUnreachable Code = "ssh_unreachable"
	CodeSSHAuthFailed  Code = "ssh_auth_failed"
	CodeSSHHostKey     Code = "ssh_host_key_rejected"
)

func ClassifySSHConnection(err error) error {
	if err == nil ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if _, ok := errors.AsType[*CLIError](err); ok {
		return err
	}
	code, hint := sshFailure(err)
	return &CLIError{Code: code, Message: err.Error(), Hint: hint, wrapped: err}
}

func sshFailure(err error) (code Code, hint string) {
	_, keyMismatch := errors.AsType[*knownhosts.KeyError](err)
	_, keyRevoked := errors.AsType[*knownhosts.RevokedError](err)
	switch {
	case keyMismatch || keyRevoked:
		return CodeSSHHostKey,
			"Verify the host's key, then update its entry in your known_hosts file."
	case strings.Contains(err.Error(), "unable to authenticate"):
		return CodeSSHAuthFailed,
			"Check the SSH user and that the host accepts one of your keys."
	default:
		return CodeSSHUnreachable,
			"Check the host name and port, and that the SSH server is running and reachable."
	}
}
