package activity

import (
	"errors"
	"path"
	"regexp"
	"strings"

	"github.com/devsy-org/devsy/pkg/provider"
)

const shellProgram = "shell"

var plainProgram = regexp.MustCompile(`^[A-Za-z0-9_./+-]+$`)

type exitStatus interface{ ExitStatus() int }

func RecordCommand(ws *provider.Workspace, program string, err error) {
	detail := Detail{Program: Program(program)}
	var status exitStatus
	switch {
	case err == nil:
		code := 0
		detail.ExitCode = &code
	case errors.As(err, &status):
		code := status.ExitStatus()
		detail.ExitCode = &code
	}
	Record(CommandRun, ws, err, detail)
}

func Program(command string) string {
	fields := strings.Fields(command)
	if len(fields) == 0 || !plainProgram.MatchString(fields[0]) {
		return shellProgram
	}
	return path.Base(fields[0])
}
