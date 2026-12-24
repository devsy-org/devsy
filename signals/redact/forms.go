package redact

import (
	"encoding/base64"
	"net/url"
	"slices"
	"strings"
)

// minDerivedForm keeps one- and two-byte values from masking every short
// base64 or percent-encoded fragment.
const minDerivedForm = 4

// foldedPatternSet also returns the percent-encoded forms, whose escape hex
// digits match in either case.
func foldedPatternSet(values []string) ([]string, foldedSet) {
	set := patternBuilder{seen: make(map[string]struct{}, len(values)), folded: make(foldedSet)}
	for _, value := range values {
		set.add(value, 1)
	}
	for _, value := range values {
		for _, form := range escapedForms(value) {
			set.add(form, 1)
		}
		for _, form := range urlForms(value) {
			set.addFolded(form, minDerivedForm)
		}
		for _, form := range base64Forms(value) {
			set.add(form, minDerivedForm)
		}
	}
	return set.patterns, set.folded
}

type patternBuilder struct {
	patterns []string
	seen     map[string]struct{}
	folded   foldedSet
}

func (b *patternBuilder) addFolded(pattern string, minimum int) {
	if len(pattern) >= minimum {
		b.folded[pattern] = struct{}{}
	}
	b.add(pattern, minimum)
}

func (b *patternBuilder) add(pattern string, minimum int) {
	if len(pattern) < minimum {
		return
	}
	if _, ok := b.seen[pattern]; ok {
		return
	}
	b.seen[pattern] = struct{}{}
	b.patterns = append(b.patterns, pattern)
}

// foldedSet holds the patterns whose percent-escape hex digits match in either
// case. Every other byte of a pattern stays case sensitive.
type foldedSet map[string]struct{}

func urlForms(value string) []string {
	forms := []string{url.QueryEscape(value), url.PathEscape(value), componentEscape(value)}
	for _, form := range slices.Clip(forms) {
		forms = append(forms, lowerPercentHex(form))
	}
	return forms
}

// componentEscape follows JavaScript encodeURIComponent, which leaves
// !'()* unescaped where url.QueryEscape escapes them.
func componentEscape(value string) string {
	var out strings.Builder
	for i := range len(value) {
		c := value[i]
		if isComponentSafe(c) {
			out.WriteByte(c)
			continue
		}
		out.WriteByte('%')
		out.WriteByte("0123456789ABCDEF"[c>>4])
		out.WriteByte("0123456789ABCDEF"[c&15])
	}
	return out.String()
}

func isComponentSafe(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return strings.IndexByte("-_.~!*'()", c) >= 0
}

func lowerPercentHex(form string) string {
	out := []byte(form)
	for i := 0; i+2 < len(out); i++ {
		if out[i] != '%' {
			continue
		}
		for j := i + 1; j <= i+2; j++ {
			if out[j] >= 'A' && out[j] <= 'F' {
				out[j] += 'a' - 'A'
			}
		}
	}
	return string(out)
}

// base64Forms covers both alphabets, padded and unpadded, and the three
// alignments a value can have inside a longer base64 string.
func base64Forms(value string) []string {
	var forms []string
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding} {
		full := enc.EncodeToString([]byte(value))
		forms = append(forms, full, strings.TrimRight(full, "="))
		for pad := range 3 {
			forms = append(forms, alignedForm(enc, value, pad))
		}
	}
	return forms
}

// alignedForm is the part of the encoding that does not change with the
// bytes around the value, when the value starts pad bytes into a group.
func alignedForm(enc *base64.Encoding, value string, pad int) string {
	data := append(make([]byte, pad), value...)
	encoded := enc.WithPadding(base64.NoPadding).EncodeToString(data)
	return encoded[(pad*8+5)/6 : len(data)*8/6]
}
