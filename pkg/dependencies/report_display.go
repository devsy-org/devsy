package dependencies

import (
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Callers may print a path as rich text. A path that could pass for another
// one, or that a viewer could turn into a link or a credential, is left out of
// the report and never repaired. Validation has already bounded and redacted
// every path.
//
// The rules fail closed, so some real paths are omitted: a ':' anywhere but a
// drive prefix, Devanagari and other scripts whose vowel signs are combining
// marks, and a word that mixes Han and Latin letters, such as one named after a
// project in Chinese followed by "app". The report then says unknown.
func displaySafePath(path string) bool {
	composed := norm.NFC.String(path)
	return !hasUnreviewedColon(path) && strings.IndexFunc(composed, unsafeDisplayRune) == -1 &&
		!mixesScripts(path) && !credentialShaped(path)
}

// A ':' starts a URL scheme, user info or a stream name, so only the drive
// letter of a Windows path and the extended-length prefix may carry one.
func hasUnreviewedColon(path string) bool {
	rest := strings.TrimPrefix(path, `\\?\`)
	if len(rest) >= 2 && isASCIILetter(rest[0]) && rest[1] == ':' {
		rest = rest[2:]
	}
	return strings.Contains(rest, ":")
}

func isASCIILetter(character byte) bool {
	return character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

// Names that mark a key=value segment as a credential. The production redactor
// changes only registered secrets and URL user info, so this shape needs a rule.
var sensitiveKeys = []string{
	"token", "secret", "password", "passwd", "pwd", "apikey", "api_key", "auth", "credential",
}

func credentialShaped(path string) bool {
	segments := strings.FieldsFunc(path, func(character rune) bool {
		return character == '/' || character == '\\'
	})
	return slices.ContainsFunc(segments, sensitiveAssignment)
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

// Combining marks that stay after composition, private-use characters and every
// space but ASCII space let two different paths look alike. A decomposed accent
// such as e plus U+0301 composes to one letter, so it is not a mark here.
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
