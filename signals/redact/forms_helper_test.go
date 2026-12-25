package redact

// patternSet returns the values plus every encoded form that must be masked.
func patternSet(values []string) []string {
	patterns, _ := foldedPatternSet(values)
	return patterns
}
