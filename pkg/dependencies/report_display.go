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
// drive prefix, any of & < > [ ] ` " %, a UNC path, Devanagari and other
// scripts whose vowel signs are combining marks, and a word that mixes Han and
// Latin letters, such as one named after a project in Chinese followed by "app",
// and any name that starts like a vendor credential or reads as an email
// address. The rules run on the canonical and the compatibility form, because
// compatibility folding turns U+FF1A into ':' and full-width letters into ASCII.
// The report then says unknown.
func displaySafePath(path string) bool {
	return displayRulesHold(norm.NFC.String(path)) && displayRulesHold(norm.NFKC.String(path))
}

func displayRulesHold(form string) bool {
	return !hasUnreviewedColon(form) && !hasMarkupOrLinkShape(form) &&
		strings.IndexFunc(form, unsafeDisplayRune) == -1 &&
		!mixesScripts(form) && !misplacedJoiner(form) &&
		!credentialShaped(form) && !tokenShaped(form)
}

// These characters build links, tags and entities in Markdown and HTML, where
// an entity such as &#58; decodes to the ':' that the colon rule refuses. A
// leading // or \\ names a host. A www. in any case is linked on its own, also after
// a space or a parenthesis. The apostrophe is allowed: it breaks out of no context
// that reads these paths (encoding/json, Markdown), but it would in a single-quoted
// HTML attribute or a shell word, so a consumer in those contexts must escape.
func hasMarkupOrLinkShape(path string) bool {
	rest := strings.TrimPrefix(path, `\\?\`)
	if strings.ContainsAny(path, "&<>[]`\"%") || strings.HasPrefix(path, "//") ||
		strings.HasPrefix(rest, `\\`) {
		return true
	}
	return strings.Contains(strings.ToLower(path), "www.")
}

func pathSegments(path string) []string {
	return strings.FieldsFunc(path, func(character rune) bool {
		return character == '/' || character == '\\'
	})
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
	return slices.ContainsFunc(pathSegments(path), sensitiveAssignment)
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

// Combining marks that stay after composition, private-use characters, every
// space but ASCII space and non-ASCII punctuation or symbols let two different
// paths look alike: U+FF1A for ':' and U+2215 for '/' turn into the real
// character under NFKC. A decomposed accent such as e plus U+0301 composes to
// one letter, so it is not a mark here. Format characters are invisible or
// reorder text: bidi overrides, isolates, zero-width space, the byte order
// mark and the soft hyphen. Only U+200C stays, because Persian words need it.
func unsafeDisplayRune(character rune) bool {
	return unicode.In(character, unicode.Mn, unicode.Me, unicode.Co) ||
		(unicode.Is(unicode.Zs, character) && character != ' ') ||
		unprintableReportRune(character) ||
		(character > unicode.MaxASCII && symbolOrFoldsToSeparator(character))
}

const zeroWidthNonJoiner = '\u200c'

// Control and separator characters, format characters other than the joiner,
// and the blank fillers that draw nothing although they are letters or
// symbols: Hangul and Halfwidth Hangul fillers, braille blank and the object
// replacement character.
func unprintableReportRune(character rune) bool {
	switch character {
	case '\u3164', '\uffa0', '\u115f', '\u1160', '\u2800', '\ufffc':
		return true
	}
	return reportControlRune(character) || unassignedIgnorable(character) ||
		(unicode.Is(unicode.Cf, character) && character != zeroWidthNonJoiner)
}

// Default-ignorable code points that have no category of their own: U+2065,
// U+FFF0 to U+FFF8 and the tag block, which holds U+E0000 and unassigned ones,
// plus the noncharacters. The variation selectors in between are marks that
// Japanese names use.
func unassignedIgnorable(character rune) bool {
	inTagBlock := character >= 0xe0000 && character <= 0xe00ff ||
		character >= 0xe01f0 && character <= 0xe0fff
	return character == '\u2065' || character >= '\ufff0' && character <= '\ufff8' ||
		inTagBlock || noncharacter(character)
}

// Noncharacters are never assigned: U+FDD0 to U+FDEF and the last two code
// points of every plane.
func noncharacter(character rune) bool {
	return character >= 0xfdd0 && character <= 0xfdef || character&0xfffe == 0xfffe
}

// Inside a Latin word the joiner would make doc<U+200C>ker read as docker and
// hide a token prefix from the byte rules, so it must sit between two letters
// of a script other than Latin, not a mathematical letter.
func misplacedJoiner(path string) bool {
	runes := []rune(path)
	for i, character := range runes {
		if character != zeroWidthNonJoiner {
			continue
		}
		if i == 0 || i == len(runes)-1 ||
			!nonLatinLetter(runes[i-1]) || !nonLatinLetter(runes[i+1]) {
			return true
		}
	}
	return false
}

// Mathematical letters are in the common script and fold to Latin under NFKC,
// so a letter counts only when it belongs to a script of its own.
func nonLatinLetter(character rune) bool {
	return unicode.IsLetter(character) && !unicode.Is(unicode.Latin, character) &&
		!unicode.Is(unicode.Common, character) && !unicode.Is(unicode.Inherited, character)
}

// Some single symbols, such as U+2100, expand to text that holds a separator
// when folded, so they read as a path of their own.
func symbolOrFoldsToSeparator(character rune) bool {
	return unicode.In(character, unicode.Sm, unicode.Sk, unicode.Po, unicode.Pd) ||
		strings.ContainsAny(norm.NFKC.String(string(character)), "/\\")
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
