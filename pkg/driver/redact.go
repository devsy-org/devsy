package driver

import (
	"slices"
	"strings"
)

func RedactArgs(args []string) string {
	return strings.Join(RedactedArgs(args), " ")
}

func RedactedArgs(args []string) []string {
	redacted := slices.Clone(args)
	for i := 0; i < len(redacted); i++ {
		if isAssignmentFlag(redacted[i]) {
			if i+1 < len(redacted) {
				redacted[i+1] = maskAssignment(redacted[i+1])
				i++
			}
			continue
		}
		redacted[i] = maskJoinedFlag(redacted[i])
	}
	return redacted
}

func maskJoinedFlag(arg string) string {
	if flag, value, found := strings.Cut(arg, "="); found && isAssignmentFlag(flag) {
		return flag + "=" + maskAssignment(value)
	}
	if attached, found := strings.CutPrefix(arg, "-e"); found && !strings.HasPrefix(attached, "=") {
		return "-e" + maskAssignment(attached)
	}
	return arg
}

func isAssignmentFlag(arg string) bool {
	return arg == "-e" || arg == "--env" || arg == "--build-arg"
}

func maskAssignment(assignment string) string {
	key, _, found := strings.Cut(assignment, "=")
	if !found {
		return assignment
	}
	return key + "=****"
}
