package dependencies

import (
	"slices"
	"strings"
	"unicode"
)

// Prefixes of credentials that vendors issue. A word that has one at its start,
// or right after a character that is not a letter or digit, is left out even
// when the rest is not a real secret. There is no entropy rule, because Nix
// store and overlay hashes look random and are ordinary paths.
var vendorTokenPrefixes = []string{
	"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "glpat-", "sk-", "sk_live_", "AIza",
}

// Issued tokens whose prefix is also an ordinary name: Hugging Face and npm
// tokens end in a fixed run of letters and digits, so hf_transfer and
// npm_config_cache are paths, not secrets.
var fixedLengthTokens = []struct {
	prefix string
	length int
}{{"hf_", 34}, {"npm_", 36}}

func tokenShaped(path string) bool {
	return slices.ContainsFunc(pathSegments(path), segmentCarriesCredential)
}

func segmentCarriesCredential(word string) bool {
	if emailShaped(word) {
		return true
	}
	for i := range len(word) {
		if (i == 0 || !isASCIIAlphanumeric(word[i-1])) && vendorToken(word[i:]) {
			return true
		}
	}
	return false
}

func isASCIIAlphanumeric(character byte) bool {
	return isASCIILetter(character) || character >= '0' && character <= '9'
}

func vendorToken(text string) bool {
	for _, prefix := range vendorTokenPrefixes {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return fixedLengthToken(text) || slackAppToken(text) || slackToken(text) ||
		webToken(text) || awsKeyID(text)
}

func fixedLengthToken(text string) bool {
	for _, token := range fixedLengthTokens {
		rest, found := strings.CutPrefix(text, token.prefix)
		if found && alphanumericRun(rest) >= token.length {
			return true
		}
	}
	return false
}

func alphanumericRun(text string) int {
	length := 0
	for length < len(text) && isASCIIAlphanumeric(text[length]) {
		length++
	}
	return length
}

// A Slack app token reads xapp-<digits>-, which xapp-defaults does not.
func slackAppToken(text string) bool {
	rest, found := strings.CutPrefix(text, "xapp-")
	if !found {
		return false
	}
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	return digits > 0 && len(rest) > digits+1 && rest[digits] == '-'
}

// Prefixes of AWS access key and principal IDs.
var awsIDPrefixes = []string{
	"AKIA", "ASIA", "AIDA", "AROA", "ABIA", "ACCA", "ANPA", "ANVA", "AGPA", "APKA",
}

// An ID is one of those prefixes and 16 more capitals or digits, so a
// directory named ASIA or ASIAN stays.
func awsKeyID(text string) bool {
	const idLength = 16
	if len(text) < 4+idLength || !slices.Contains(awsIDPrefixes, text[:4]) {
		return false
	}
	for i := 4; i < 4+idLength; i++ {
		if !isUpperOrDigit(text[i]) {
			return false
		}
	}
	return true
}

func isUpperOrDigit(character byte) bool {
	return character >= 'A' && character <= 'Z' || character >= '0' && character <= '9'
}

func slackToken(text string) bool {
	return len(text) > 4 && strings.HasPrefix(text, "xox") &&
		strings.IndexByte("abprs", text[3]) >= 0 && text[4] == '-'
}

func webToken(text string) bool {
	return strings.HasPrefix(text, "eyJ") && strings.Count(text, ".") >= 2
}

// An address has a top-level name that starts with letters. Homebrew versions
// such as node@20 and python@3.12 end in digits, so they stay.
func emailShaped(word string) bool {
	at := strings.LastIndexByte(word, '@')
	if at <= 0 {
		return false
	}
	domain := word[at+1:]
	dot := strings.LastIndexByte(domain, '.')
	if dot <= 0 {
		return false
	}
	letters := 0
	for _, character := range domain[dot+1:] {
		if !unicode.IsLetter(character) {
			break
		}
		letters++
	}
	return letters >= 2
}
