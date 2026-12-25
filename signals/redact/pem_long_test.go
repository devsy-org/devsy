package redact

import (
	"strings"
	"testing"
)

func chunksOf(input string, size int) []string {
	var chunks []string
	for start := 0; start < len(input); start += size {
		chunks = append(chunks, input[start:min(start+size, len(input))])
	}
	return chunks
}

func TestPEMLabelGrammar(t *testing.T) {
	t.Parallel()
	word := strings.Repeat("W", 5000)
	tests := map[string]bool{
		"PRIVATE KEY":                            true,
		"A B C D E F G H I PRIVATE KEY":          true,
		word + " " + word + " PRIVATE KEY":       true,
		"PGP PRIVATE KEY BLOCK":                  true,
		"rsa private key":                        true,
		"RSA \t  PRIVATE\t\tKEY ":                true,
		"ML-DSA-44 PRIVATE KEY":                  true,
		"F\u00d6O PRIVATE KEY":                   true,
		"UNKNOWN THING PRIVATE KEY":              true,
		labelPublic:                              false,
		labelCert:                                false,
		labelPGPPub:                              false,
		labelPGPSig:                              false,
		labelPGPMsg:                              false,
		"PRIVATE KEY INFO":                       true,
		"X PRIVATE KEY Y":                        true,
		"PRIVATE KEYS":                           false,
		"MYPRIVATE KEY":                          false,
		"PRIVATE":                                false,
		"PRIVATE\u00a0KEY":                       false,
		strings.Repeat("W", pemLabelMax-1) + "K": false,
		// A label past the bound cannot be read, so it opens a block.
		strings.Repeat("W", pemLabelMax) + "K": true,
	}
	for label, want := range tests {
		for _, dashes := range []string{pemDashes4, pemDashes} {
			line := dashes + "BEGIN " + label + dashes
			if _, got := pemOpenIn(line); got != want {
				t.Errorf(
					"%d dashes, label %.40q: open = %v, want %v",
					len(dashes),
					label,
					got,
					want,
				)
			}
		}
	}
}

func TestPEMRollMatchesWholeText(t *testing.T) {
	t.Parallel()
	fragments := append(
		tokenFragments(),
		pemBeginRSA,
		pemEndRSA,
		"-----BEGIN A PRIVATE KEY",
		"END A PRIVATE KEY-----",
		"----",
		"-----",
		" \t",
		"\n",
		"\r",
		"---BEGIN",
		" PRIVATE KEY ----",
	)
	rng := uint32(11)
	for range 30000 {
		var input strings.Builder
		for range int(next(&rng) % 24) {
			input.WriteString(fragments[int(next(&rng))%len(fragments)])
		}
		text := input.String()
		size := 1 + int(next(&rng)%40)
		var roll pemRoll
		for start := 0; start < len(text); start += size {
			roll.feed(text[start:min(start+size, len(text))])
		}
		if label, open := pemOpenIn(text); roll.open != open || roll.label != label {
			t.Fatalf("roll of %q in %d-byte pieces = (%q, %t), whole text = (%q, %t)",
				text, size, roll.label, roll.open, label, open)
		}
	}
}

func TestPEMRollDoesNotBufferClosingDashes(t *testing.T) {
	t.Parallel()
	label := strings.Repeat("A", pemLabelMax-len(" PRIVATE KEY")) + " PRIVATE KEY"
	var roll pemRoll
	roll.feed(pemDashes + "BEGIN " + label)
	roll.feed("---")
	if len(roll.m.label) > pemLabelMax {
		t.Fatalf("held %d label bytes, limit %d", len(roll.m.label), pemLabelMax)
	}
	roll.feed("-")
	if !roll.open || roll.label != strings.ToLower(label) {
		t.Fatalf(
			"open = %t, label has %d bytes; want open with the full label",
			roll.open,
			len(roll.label),
		)
	}
}
