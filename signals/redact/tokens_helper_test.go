package redact

// containsToken reports whether value holds a token-shaped credential: a
// GitHub token (ghp_, gho_, ghs_, ghu_, github_pat_), a JWT, an AWS access key
// id, a PEM private key block, or a Bearer or Basic header value. It reads
// the value once and never uses a regular expression.
func containsToken(value string) bool {
	return len(tokenSpans(value)) > 0
}

// tokenSpans returns the byte ranges of the token shapes in text, in order and
// without overlap. A Bearer or Basic range covers the value, not the scheme.
func tokenSpans(text string) []matchSpan {
	return scanTokensWithSchemes(text)
}
