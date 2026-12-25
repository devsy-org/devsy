package redact

import (
	"math"
	"strings"
	"testing"
)

const directPathSecret = "hunter2-secret"

func directPathSamples() []string {
	nested := `{"a":"{\"b\":\"{\\\"token\\\":\\\"abc123def456\\\"}\"}"}`
	return []string{
		"plain text with no secret",
		"value 12 ok",
		"token=abc123def456 and more text",
		"password: hunter2-secret end",
		`{"k":"` + directPathSecret + `","n":1}`,
		`before {"password":"x","list":[1,2,{"t":"` + directPathSecret + `"}]} after`,
		nested,
		"embedded " + nested + " tail hunter2-secret",
		"line one\nauthorization: Bearer abc.def.ghi\nline three",
		"unicode \u00e9\u2028 \xff bad byte token=abc123def456",
		strings.Repeat("password=x ", 40),
		"[1,2,3] and [\"hunter2-secret\"]",
	}
}

// The direct path is the redactor as it comes. It must give what the copy
// that marks nested strings as sized gives, for the masks that take the
// direct path and for a long mask, where a string that fits is then redacted
// with that copy.
func TestDirectRedactEqualsSizedRedact(t *testing.T) {
	t.Parallel()
	redactors := map[string]*Redactor{
		"default mask": New(Options{}),
		"registered":   New(Options{Values: []string{directPathSecret}}),
		"short mask":   New(Options{Values: []string{directPathSecret}, Mask: "[hidden]"}),
		"mask of 64": New(
			Options{Values: []string{directPathSecret}, Mask: strings.Repeat("M", 64)},
		),
		"long mask": New(
			Options{Values: []string{directPathSecret}, Mask: strings.Repeat("M", 100)},
		),
		"long no values":  New(Options{Mask: strings.Repeat("M", 100)}),
		"multi registers": New(Options{Values: []string{directPathSecret, "abc123def456"}}),
	}
	for name, r := range redactors {
		for _, sample := range directPathSamples() {
			s := &jsonSanitizer{r: r, left: math.MaxInt32}
			if direct, sized := r.Redact(sample), s.redactSized(sample); direct != sized {
				t.Errorf("%s: %q\n direct %q\n sized  %q", name, sample, direct, sized)
			}
		}
	}
}

// A string that needs no size check is redacted without a copy of the
// redactor, so the walk allocates what Redact and the match check do.
//
//nolint:paralleltest // allocation is counted per process
func TestDirectPathAddsNoAllocationsToRedact(t *testing.T) {
	if raceEnabled {
		t.Skip("race instrumentation adds allocation, so the figure does not compare")
	}
	redactors := map[string]*Redactor{
		"default mask": New(Options{}),
		"registered":   New(Options{Values: []string{directPathSecret}}),
		"mask of 64":   New(Options{Mask: strings.Repeat("M", 64)}),
	}
	for name, r := range redactors {
		for _, sample := range directPathSamples() {
			s := &jsonSanitizer{r: r, left: math.MaxInt32}
			plain := testing.AllocsPerRun(20, func() { r.Redact(sample) })
			match := testing.AllocsPerRun(20, func() { r.matchesString(sample) })
			walked := testing.AllocsPerRun(20, func() { s.str(sample) })
			if walked > plain+match {
				t.Errorf(
					"%s: %q allocates %.0f in the walk, %.0f in Redact and %.0f to match",
					name, sample, walked, plain, match,
				)
			}
		}
	}
}
