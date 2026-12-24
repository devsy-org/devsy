package redact

import (
	"strings"
	"testing"
)

const (
	partialKeyMask  = "pass"
	partialKeyValue = "zzz"
)

func streamAtEverySplit(r *Redactor, input string) []string {
	outputs := make([]string, 0, len(input)+1)
	for cut := range len(input) + 1 {
		stream := openStream(r)
		outputs = append(
			outputs,
			stream.RedactChunk(input[:cut])+stream.RedactChunk(input[cut:])+stream.Flush(),
		)
	}
	return outputs
}

func streamBytewise(r *Redactor, input string) string {
	stream := openStream(r)
	var out strings.Builder
	for i := range len(input) {
		out.WriteString(stream.RedactChunk(input[i : i+1]))
	}
	return out.String() + stream.Flush()
}

func TestStreamWritesTheDefaultMaskWhateverMaskTheRedactorHas(t *testing.T) {
	t.Parallel()
	inputs := []string{
		"\"password\": " + oracleCanary + "\npublic tail\n",
		"\"zzzword\"\n: {\n\"note\":\"public\"\n}\nafter\n",
		"zzzword: public\n",
		"log \"zzzword\"\n: {\n\"note\":\"public\"\n}\nafter\n",
	}
	masks := []string{
		"[",
		"]",
		"{x}",
		"[a][b]",
		"[don't show]",
		" ",
		" , ",
		"\n",
		"x:y,z",
		`a"b`,
		`a\b`,
		partialKeyMask,
		keyPassword,
		"--password",
		"HIDDEN",
		testProviderMask,
		strings.Repeat("x", 1<<16),
	}
	for _, input := range inputs {
		want := streamAtEverySplit(New(Options{Values: []string{partialKeyValue}}), input)
		for _, mask := range masks {
			r := New(Options{Mask: mask, Values: []string{partialKeyValue}})
			for cut, got := range streamAtEverySplit(r, input) {
				if got != want[cut] || strings.Contains(got, oracleCanary) {
					t.Fatalf("mask %.20q cut %d: %q, want %q", mask, cut, got, want[cut])
				}
			}
			if got := streamBytewise(r, input); got != want[0] {
				t.Fatalf("mask %.20q one-byte chunks: %q, want %q", mask, got, want[0])
			}
		}
	}
}

func TestStreamOutputFedBackKeepsThePublicText(t *testing.T) {
	t.Parallel()
	input := "\"password\": " + oracleCanary + "\npublic tail\nzzzword: public\n"
	for _, mask := range []string{"", partialKeyMask, "[a][b]", " ", testProviderMask} {
		r := New(Options{Mask: mask, Values: []string{partialKeyValue}})
		for cut, first := range streamAtEverySplit(r, input) {
			second := streamAtEverySplit(r, first)[len(first)/2]
			if strings.Contains(second, oracleCanary) || second != first ||
				!strings.Contains(second, "public tail\n") {
				t.Fatalf("mask %q cut %d: first %.80q, second %.80q", mask, cut, first, second)
			}
		}
	}
}
