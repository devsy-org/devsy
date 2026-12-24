package redact

import (
	"encoding/json"
	"math/bits"
	"strconv"
	"unicode/utf8"
)

// asciiCounts is how many times each ASCII byte occurs in a text.
type asciiCounts [utf8.RuneSelf]int

// expansions holds what one round of JSON encoding turns an ASCII byte into,
// quotes left out, worked out once per byte for the call that holds it.
type expansions [utf8.RuneSelf]string

func (e *expansions) of(c byte) string {
	if e[c] == "" {
		encoded, _ := json.Marshal(string([]byte{c}))
		e[c] = string(encoded[1 : len(encoded)-1])
	}
	return e[c]
}

// encode counts the text after one more round of encoding and returns the
// bytes it holds.
func (c *asciiCounts) encode(e *expansions) int {
	var next asciiCounts
	for b, n := range c {
		if n == 0 {
			continue
		}
		expansion := e.of(byte(b))
		for i := range len(expansion) {
			next[expansion[i]] += n
		}
	}
	*c = next
	return c.total()
}

func (c *asciiCounts) total() int {
	total := 0
	for _, n := range c {
		total += n
	}
	return total
}

// maskCounts splits mask into the ASCII bytes a first round of encoding
// reads, the bytes of the escapes that round writes for a rune, and the bytes
// of runes it leaves alone.
func maskCounts(mask string) (plain, escaped asciiCounts, other int) {
	for i := 0; i < len(mask); {
		piece, size := encodedPiece(mask[i:])
		switch {
		case piece == "":
			other += size
		case len(piece) > 1:
			for j := range len(piece) {
				escaped[piece[j]]++
			}
		default:
			plain[piece[0]]++
		}
		i += size
	}
	return plain, escaped, other
}

// encodedMaskLen is the length of mask, quotes left out, after levels rounds
// of JSON string encoding, saturated one past the render cap. It counts
// without building the encoded text, round by round on the count of each byte,
// and stops when the count passes the cap, so no depth is cut off short of the
// bytes it adds.
func encodedMaskLen(mask string, levels int) int {
	if len(mask) > sanitizeJSONMaskMax {
		return sanitizeJSONRendered + 1
	}
	plain, escaped, other := maskCounts(mask)
	var e expansions
	for round := 1; round <= levels; round++ {
		if other+plain.encode(&e) > sanitizeJSONRendered {
			return sanitizeJSONRendered + 1
		}
		if round == 1 {
			plain.add(&escaped)
		}
	}
	plain.add(&escaped)
	return min(other+plain.total(), sanitizeJSONRendered+1)
}

// add moves the counts of from into c.
func (c *asciiCounts) add(from *asciiCounts) {
	for b, n := range from {
		c[b] += n
		from[b] = 0
	}
}

// encodedPiece is the text a leading rune becomes under one round of
// encoding when that is not the rune itself and not more than ASCII: the
// bytes of a rune that is left alone give "".
func encodedPiece(text string) (string, int) {
	r, size := utf8.DecodeRuneInString(text)
	switch {
	case r == 0x2028 || r == 0x2029 || (r == utf8.RuneError && size == 1):
		return `\u` + strconv.FormatInt(int64(r), 16), size
	case r < utf8.RuneSelf:
		return text[:1], size
	default:
		return "", size
	}
}

// maskEscapes reports that the mask changes when JSON encodes it.
func (s *jsonSanitizer) maskEscapes() bool {
	return s.maskCost() != len(s.r.Mask())+2
}

// maskExtra is what one mask adds to the output over a probe mask of probeLen
// bytes that JSON leaves alone. A mask that escapes is escaped once for every
// document it sits in as well as for the string that holds it, so the rounds
// are read off the growth of one quote byte appended to the probe, from the
// output of redact, against short, the output with the probe.
func (s *jsonSanitizer) maskExtra(masks int, probe, short string, redact func(string) string) int {
	if !s.maskEscapes() {
		return s.maskCost() - 2 - len(probe)
	}
	growth := 1
	if masks > 0 {
		growth = max(1, (len(redact(probe+`"`))-len(short))/masks)
	}
	rounds := bits.Len(uint(growth-1)) + 1
	return encodedMaskLen(s.r.Mask(), rounds) - len(probe)
}
