package driver

import "strings"

func RedactArgs(args []string) string {
	redacted := make([]string, len(args))
	copy(redacted, args)
	for i := 0; i < len(redacted)-1; i++ {
		if redacted[i] != "-e" && redacted[i] != "--build-arg" {
			continue
		}
		if key, _, found := strings.Cut(redacted[i+1], "="); found {
			redacted[i+1] = key + "=****"
		}
	}
	return strings.Join(redacted, " ")
}
