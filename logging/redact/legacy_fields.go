package redact

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type fieldGrammar bool

const (
	expandedFields fieldGrammar = false
	legacyFields   fieldGrammar = true
)

const fieldAssignment = `[ \t]*[:=][ \t]*`

var (
	legacyNames       = legacyFieldNames()
	legacyFinalRunes  = legacyFieldFinalRunes()
	legacyHeaderStart = `(?i)\b((?:` + legacyNames + `)` + fieldAssignment + `)`
	legacyMemberStart = `(?i)((?:["']|\\+")(?:` + legacyNames + `)(?:["']|\\+")` + fieldAssignment + `)`
	legacyHeader      = regexp.MustCompile(legacyHeaderStart)
	legacyMember      = regexp.MustCompile(legacyMemberStart + memberQuotedValue + `?`)
	legacyEmptyHeader = regexp.MustCompile(legacyHeaderStart + `$`)
	legacyEmptyMember = regexp.MustCompile(legacyMemberStart + `(?:""|''|\\"\\")?[ \t]*$`)
)

func legacyFieldFinalRunes() string {
	var runes strings.Builder
	for _, name := range credentialFields {
		r, _ := utf8.DecodeLastRuneInString(name)
		runes.WriteRune(r)
		for fold := unicode.SimpleFold(r); fold != r; fold = unicode.SimpleFold(fold) {
			runes.WriteRune(fold)
		}
	}
	return runes.String()
}

func hasLegacyFieldSuffix(text string) bool {
	return strings.ContainsAny(text, legacyFinalRunes) && strings.ContainsAny(text, ":=")
}

func legacyFieldNames() string {
	names := make([]string, len(credentialFields))
	for i, name := range credentialFields {
		names[i] = regexp.QuoteMeta(name)
	}
	return strings.Join(names, "|")
}

func (g fieldGrammar) starts(text string, quoted bool) [][]int {
	if g == expandedFields {
		return fieldStarts(text, quoted)
	}
	if quoted {
		return legacyMember.FindAllStringSubmatchIndex(text, -1)
	}
	return legacyHeader.FindAllStringSubmatchIndex(text, -1)
}

func (g fieldGrammar) endsWithEmptyField(match string) bool {
	last := match[strings.LastIndexAny(match, "\r\n")+1:]
	if g == legacyFields {
		return legacyEmptyHeader.MatchString(last) || legacyEmptyMember.MatchString(last)
	}
	at := strings.LastIndexAny(last, ":=")
	if at < 0 {
		return false
	}
	start, quoted := credentialBefore(last, at)
	value := strings.Trim(last[at+1:], " \t")
	return start >= 0 && (value == "" || quoted && (emptyQuoted(value) || value == escapedEmpty))
}
