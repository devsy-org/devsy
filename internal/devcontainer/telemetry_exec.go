package devcontainer

import (
	"slices"
	"strings"
)

// hostOptOut returns the host's analytics opt-out as sorted KEY=VALUE pairs.
// It is empty without one.
func hostOptOut() []string {
	env := map[string]string{}
	if !addTelemetryOptOut(env) {
		return nil
	}
	pairs := make([]string, 0, len(env))
	for key, value := range env {
		pairs = append(pairs, key+"="+value)
	}
	slices.Sort(pairs)
	return pairs
}

// withOptOutShell hands the host's opt-out to the process a shell command
// starts. A container created before the opt-out never got it in its
// environment, so every exec carries it.
func withOptOutShell(command string) string {
	pairs := hostOptOut()
	if len(pairs) == 0 {
		return command
	}
	return "export " + strings.Join(pairs, " ") + "; " + command
}

// withOptOutArgv does the same for an argv exec, through env.
func withOptOutArgv(argv []string) []string {
	pairs := hostOptOut()
	if len(pairs) == 0 {
		return argv
	}
	return append(append([]string{"env"}, pairs...), argv...)
}
