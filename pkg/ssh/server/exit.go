package server

import (
	"errors"
	"io"
	"os/exec"
	"strings"

	"github.com/devsy-org/devsy/internal/ssh"
	"github.com/devsy-org/devsy/pkg/log"
)

func exitWithError(sess ssh.Session, err error) {
	if err != nil {
		if _, ok := errors.AsType[*exec.ExitError](err); !ok {
			log.Errorf("Exit error: %v", err)
			msg := strings.TrimPrefix(err.Error(), "exec: ")
			if _, err := sess.Stderr().Write([]byte(msg)); err != nil {
				log.Errorf("failed to write error to session: %v", err)
			}
		}
	}

	// always exit session
	err = sess.Exit(exitCode(err))
	if err != nil {
		if errors.Is(err, io.EOF) {
			log.Debugf("session closed before exit status: %v", err)
			return
		}
		log.Errorf("session failed to exit: %v", err)
	}
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}

	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok {
		return 1
	}

	code := exitErr.ExitCode()
	if code == -1 {
		// Map -1 to 255 to match OpenSSH behavior. -1 would be
		// transmitted as uint32(4294967295).
		// OpenSSH returns 255 for this case, and the shell does the same.
		//   - https://github.com/openssh/openssh-portable/blob/master/session.c
		code = 255
	}
	return code
}
