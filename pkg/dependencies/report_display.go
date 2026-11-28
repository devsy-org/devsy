package dependencies

import (
	"strings"
	"unicode"
)

// Callers may print a path as rich text. A path that could pass for another
// one, or that a viewer could turn into a link, is left out of the report and
// never repaired. Validation has already bounded and redacted every path.
var linkableSchemes = []string{
	"javascript:", "data:", "vbscript:", "file:", "http:", "https:", "ftp:", "mailto:",
	"ssh:", "tel:", "blob:", "about:",
}

// Names that mark a key=value segment as a credential. The production redactor
// changes only registered secrets and URL user info, so these shapes need a rule.
var sensitiveKeys = []string{
	"token", "secret", "password", "passwd", "pwd", "apikey", "api_key", "auth", "credential",
}

func displaySafePath(path string) bool {
	return strings.IndexFunc(path, unsafeDisplayRune) == -1 && !mixesScripts(path) &&
		!hasLinkableScheme(path) && !credentialShaped(path)
}

// user:password@host and token=value look like credentials wherever they sit.
// An '@' before the colon, as in node@20:beta, is not user info.
func credentialShaped(path string) bool {
	segments := strings.FieldsFunc(path, func(character rune) bool {
		return character == '/' || character == '\\'
	})
	for _, segment := range segments {
		if colon := strings.IndexByte(segment, ':'); colon >= 0 &&
			strings.Contains(segment[colon:], "@") {
			return true
		}
		if sensitiveAssignment(segment) {
			return true
		}
	}
	return false
}

func sensitiveAssignment(segment string) bool {
	equals := strings.IndexByte(segment, '=')
	if equals <= 0 {
		return false
	}
	key := strings.ToLower(segment[:equals])
	for _, name := range sensitiveKeys {
		if strings.Contains(key, name) {
			return true
		}
	}
	return false
}

// Combining marks, private-use characters and every space but ASCII space let
// two different paths look alike.
func unsafeDisplayRune(character rune) bool {
	return unicode.In(character, unicode.Mn, unicode.Me, unicode.Co) ||
		(unicode.Is(unicode.Zs, character) && character != ' ')
}

// A word that mixes Latin and other letters is how a look-alike letter hides in
// a familiar name. A word in one script is kept.
func mixesScripts(path string) bool {
	words := strings.FieldsFunc(
		path,
		func(character rune) bool { return !unicode.IsLetter(character) },
	)
	for _, word := range words {
		latin, other := false, false
		for _, character := range word {
			if unicode.Is(unicode.Latin, character) {
				latin = true
			} else {
				other = true
			}
		}
		if latin && other {
			return true
		}
	}
	return false
}

func hasLinkableScheme(path string) bool {
	tokens := strings.FieldsFunc(strings.ToLower(path), func(character rune) bool {
		return character == '/' || character == '\\' || unicode.IsSpace(character)
	})
	for _, token := range tokens {
		for _, scheme := range linkableSchemes {
			if strings.HasPrefix(token, scheme) {
				return true
			}
		}
	}
	return false
}
