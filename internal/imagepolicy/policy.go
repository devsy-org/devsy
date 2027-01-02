// Package imagepolicy decides which images a workspace may be made from.
package imagepolicy

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/distribution/reference"
)

// ErrorPrefix starts every refusal, so that callers of the CLI can tell one
// from other failures.
const ErrorPrefix = "image not allowed: "

var ErrNotAllowed = errors.New(strings.TrimSuffix(ErrorPrefix, ": "))

type pattern struct {
	repository *regexp.Regexp
	tag        string
	digest     string
}

// Policy is a list of allowed image patterns. An empty policy allows anything.
type Policy []pattern

// Parse reads patterns such as "ghcr.io/acme/**", where "*" stands for one
// path segment and "**" for everything that follows.
func Parse(values []string) (Policy, error) {
	policy := make(Policy, 0, len(values))
	for _, value := range values {
		parsed, err := parsePattern(strings.TrimSpace(value))
		if err != nil {
			return nil, fmt.Errorf("allowed image %q: %w", value, err)
		}
		policy = append(policy, parsed)
	}
	return policy, nil
}

var patternPath = regexp.MustCompile(`^[a-z0-9._:*-]+(/[a-z0-9._*-]+)*$`)

func parsePattern(value string) (pattern, error) {
	var parsed pattern
	value, parsed.digest, _ = strings.Cut(value, "@")
	if colon := strings.LastIndex(value, ":"); colon > strings.LastIndex(value, "/") {
		value, parsed.tag = value[:colon], value[colon+1:]
	}
	if !patternPath.MatchString(value) {
		return parsed, errors.New("is not a registry path")
	}
	if value != "**" {
		value = normalize(value)
	}
	expression := regexp.QuoteMeta(value)
	expression = strings.ReplaceAll(expression, `\*\*`, `.+`)
	expression = strings.ReplaceAll(expression, `\*`, `[^/]+`)
	var err error
	parsed.repository, err = regexp.Compile("^" + expression + "$")
	return parsed, err
}

// normalize expands Docker Hub short names the way Docker does.
func normalize(path string) string {
	first, rest, nested := strings.Cut(path, "/")
	switch {
	case !nested:
		return "docker.io/library/" + path
	case first == "index.docker.io":
		return "docker.io/" + rest
	case strings.ContainsAny(first, ".:*") || first == "localhost":
		return path
	default:
		return "docker.io/" + path
	}
}

// Check returns an error starting with ErrorPrefix when the reference is not
// allowed.
func (p Policy) Check(image string) error {
	if len(p) == 0 {
		return nil
	}
	named, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return Refuse("%q is not an image reference Devsy can check", image)
	}
	for _, allowed := range p {
		if allowed.matches(named) {
			return nil
		}
	}
	return Refuse("%s is not on the allowed list", image)
}

// CheckRepository is Check for a repository whose tag Devsy chooses itself.
func (p Policy) CheckRepository(repository string) error {
	if len(p) == 0 {
		return nil
	}
	named, err := reference.ParseNormalizedNamed(repository)
	if err != nil {
		return Refuse("%q is not a repository Devsy can check", repository)
	}
	for _, allowed := range p {
		if allowed.tag == "" && allowed.digest == "" &&
			allowed.repository.MatchString(named.Name()) {
			return nil
		}
	}
	return Refuse("repository %s is not on the allowed list", repository)
}

// Refuse builds a refusal.
func Refuse(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrNotAllowed}, args...)...)
}

func (p pattern) matches(named reference.Named) bool {
	if !p.repository.MatchString(named.Name()) {
		return false
	}
	digested, hasDigest := named.(reference.Digested)
	if p.digest != "" && (!hasDigest || digested.Digest().String() != p.digest) {
		return false
	}
	if p.tag == "" {
		return true
	}
	if tagged, ok := named.(reference.Tagged); ok {
		return tagged.Tag() == p.tag
	}
	return !hasDigest && p.tag == "latest"
}
