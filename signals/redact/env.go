package redact

import (
	"slices"
	"strings"
)

const (
	// minCredentialEnvBytes is the shortest value registered from a variable
	// whose name is a credential word.
	minCredentialEnvBytes = 4
	// minEnvBytes is the shortest value registered from any other variable.
	// Shorter values are flags and ports, and masking them hides ordinary text.
	minEnvBytes = 8
)

// envMinimum is the shortest value to register for a variable name, or 0 when
// the name is not a credential. A name that matches only through the AUTH
// segment rule holds flags such as DISABLE_AUTH=true, so it keeps the ordinary
// minimum.
func envMinimum(key string) int {
	switch {
	case credentialKey(key):
		return minCredentialEnvBytes
	case hasAuthSegment(key):
		return minEnvBytes
	}
	return 0
}

func isAuthSeparator(r rune) bool {
	letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
	return !letter && (r < '0' || r > '9')
}

// hasAuthSegment reports a segment of key, split on bytes that are not
// letters or digits, that equals AUTH. GITHUB_AUTH and AUTH_USER match;
// AUTHOR and OAUTHLIB do not.
func hasAuthSegment(key string) bool {
	segments := strings.FieldsFunc(key, isAuthSeparator)
	return slices.ContainsFunc(segments, func(segment string) bool {
		return strings.EqualFold(segment, "auth")
	})
}

// isFlagValue reports an on/off switch value, whole and in any case. A
// variable such as NATIVE_CREDENTIAL_TESTS=true carries no secret, and
// registering true or 1 would mask them in unrelated output.
func isFlagValue(value string) bool {
	switch strings.ToLower(value) {
	case "true", "false", "yes", "no", "on", "off", "0", "1":
		return true
	}
	return false
}

// addEnvironment registers the value of an environment variable unless it is
// a flag value.
func (c *valueCollector) addEnvironment(value string, minimum int) {
	if !isFlagValue(value) {
		c.add(value, minimum)
	}
}

// environment registers the values of credential-named variables.
func (c *valueCollector) environment(entries []string) {
	for _, entry := range entries {
		key, value, ok := strings.Cut(entry, "=")
		if minimum := envMinimum(key); ok && minimum > 0 {
			c.addEnvironment(value, minimum)
		}
	}
}

// allEnvironment registers every value, with a lower minimum for credential
// names.
func (c *valueCollector) allEnvironment(entries []string) {
	for _, entry := range entries {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		minimum := envMinimum(key)
		if minimum == 0 {
			minimum = minEnvBytes
		}
		c.addEnvironment(value, minimum)
	}
}
