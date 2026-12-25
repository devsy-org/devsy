package redact

import "strings"

// probeChars are the bytes a probe mask is made of: printable ASCII that JSON
// does not escape and Go does not rewrite.
const probeChars = "!#$%'()*+,-./0123456789:;=?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[]^_`abcdefghijklmnopqrstuvwxyz{|}~ "

// probeAlphabet returns the probeChars that no registered pattern holds, in
// either ASCII case. A registered value cannot match text that holds a byte
// outside every pattern, so a probe made of these bytes is never part of a
// match and the registry treats probe output as it treats the real mask.
func (r *Redactor) probeAlphabet() string {
	if r == nil || r.matcher == nil {
		return probeChars
	}
	var free strings.Builder
	for i := range len(probeChars) {
		if !r.patternBytes[probeChars[i]] {
			free.WriteByte(probeChars[i])
		}
	}
	return free.String()
}

// absentProbe returns a string of one to three different bytes of alphabet
// that value does not contain, or "" when there is none. Different bytes leave
// the probe no border, so no two occurrences overlap and text next to a mask
// cannot complete one: the count of the probe is the count of masks. With the
// whole of probeChars, a value of at most sanitizeJSONMax (262,144) bytes holds
// at most 262,142 triples, fewer than the 704,880 triples of different bytes,
// so one is always absent. A smaller alphabet may have none.
func absentProbe(value, alphabet string) string {
	for length := 1; length <= 3; length++ {
		if probe, ok := absentOfLength(value, alphabet, length); ok {
			return probe
		}
	}
	return ""
}

func absentOfLength(value, alphabet string, length int) (string, bool) {
	size := 1
	for range length {
		size *= len(alphabet)
	}
	if size == 0 {
		return "", false
	}
	seen := make([]bool, size)
	for i := 0; i+length <= len(value); i++ {
		if code, ok := probeCode(value[i:i+length], alphabet); ok {
			seen[code] = true
		}
	}
	for code, present := range seen {
		if !present && differentBytes(code, length, len(alphabet)) {
			return probeFromCode(code, length, alphabet), true
		}
	}
	return "", false
}

// differentBytes reports that the digits of code in the given base are all
// different.
func differentBytes(code, length, base int) bool {
	var used [len(probeChars)]bool
	for range length {
		digit := code % base
		if used[digit] {
			return false
		}
		used[digit], code = true, code/base
	}
	return true
}

// probeCode reads piece as a number in base len(alphabet).
func probeCode(piece, alphabet string) (int, bool) {
	code := 0
	for i := range len(piece) {
		at := strings.IndexByte(alphabet, piece[i])
		if at < 0 {
			return 0, false
		}
		code = code*len(alphabet) + at
	}
	return code, true
}

func probeFromCode(code, length int, alphabet string) string {
	probe := make([]byte, length)
	for k := length - 1; k >= 0; k-- {
		probe[k], code = alphabet[code%len(alphabet)], code/len(alphabet)
	}
	return string(probe)
}
