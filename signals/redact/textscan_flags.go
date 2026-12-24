package redact

import "strings"

// Flag rules of the scanner: the value of a --flag or -flag pair.

// scanFlagValues masks the value of a --flag or -flag value pair whose flag is
// a credential word. A following flag is not a value.
func scanFlagValues(text string) []matchSpan {
	var spans []matchSpan
	for from := 0; ; {
		n := strings.IndexByte(text[from:], '-')
		if n < 0 {
			return spans
		}
		i := from + n
		from = i + 1
		if span, ok := flagValueAt(text, i); ok {
			spans = append(spans, span)
			from = span.end
		}
	}
}

// flagHasValue reports a value at p after blanks that began at end, and not
// the next flag.
func flagHasValue(text string, end, p int) bool {
	return p > end && p < len(text) && !flagLike(text, p)
}

// flagLike reports that the word at p is written as a flag: a long flag such
// as --verbose or --no-color, a short flag such as -v, a single-dash credential
// flag such as -password, or a lone dash. Any other word that starts with a
// dash, such as -hunter2, is a value.
func flagLike(text string, p int) bool {
	end := p
	for end < len(text) && !isRegexSpace(text[end]) {
		end++
	}
	word := text[p:end]
	switch {
	case word == "-":
		return true
	case strings.HasPrefix(word, "--"):
		return longFlagWord(word[2:])
	case strings.HasPrefix(word, "-"):
		return shortFlagWord(word[1:]) || credentialFlagWord(word[1:])
	}
	return false
}

// credentialFlagWord is the name of a single-dash flag that the flag rules
// read, so it starts the next flag and is never the value of the one before.
func credentialFlagWord(name string) bool {
	name, _, _ = strings.Cut(name, "=")
	return name != "" && isLetter(name[0]) && allKeyBytes(name) &&
		(credentialKey(name) || flagWord(name))
}

func longFlagWord(name string) bool {
	name, _, _ = strings.Cut(name, "=")
	return name != "" && isLetter(name[0]) && allKeyBytes(name)
}

func shortFlagWord(name string) bool {
	return len(name) == 1 && isLetter(name[0]) ||
		len(name) > 1 && isLetter(name[0]) && name[1] == '='
}

func allKeyBytes(word string) bool {
	for i := range len(word) {
		if !isKeyByte(word[i]) {
			return false
		}
	}
	return true
}

// flagNameStart is where the name of the flag that opens at i begins: after two
// dashes, or after one dash when a letter follows, which keeps a lone -p and a
// bare dash out of the rules. It is -1 when no flag opens at i.
func flagNameStart(text string, i int) int {
	if i > 0 && isKeyByte(text[i-1]) || i+1 >= len(text) {
		return -1
	}
	if text[i+1] == '-' {
		return i + 2
	}
	if isLetter(text[i+1]) {
		return i + 1
	}
	return -1
}

// flagValueAt is the value span of the flag that starts at i, if the flag
// is a credential word followed by a value.
func flagValueAt(text string, i int) (matchSpan, bool) {
	start := flagNameStart(text, i)
	if start < 0 {
		return matchSpan{}, false
	}
	end := start
	for end < len(text) && isKeyByte(text[end]) {
		end++
	}
	p, ok := flagValueStart(text, end, text[start:end])
	if !ok {
		return matchSpan{}, false
	}
	valueEnd := secretValueEnd(text, p)
	return matchSpan{p, valueEnd}, valueEnd > p
}

// flagValueStart is where the value of the flag named key begins, with the
// name ending at end. A credential word takes the value after blanks; a flag
// word such as pass or pwd also takes it after =, which no other rule sees
// because the key token before = starts with --.
func flagValueStart(text string, end int, key string) (int, bool) {
	p := skipBlanks(text, end)
	switch {
	case credentialKey(key):
		return p, flagHasValue(text, end, p)
	case !flagWord(key):
		return 0, false
	case end < len(text) && text[end] == '=':
		return end + 1, true
	}
	return p, flagHasValue(text, end, p)
}
