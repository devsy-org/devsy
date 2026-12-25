package redact

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	shapesFile      = "token_shapes.json"
	kindPositive    = "positive"
	kindMustPass    = "must_pass"
	shapesMinCases  = 150
	shapesMinTokens = 40
)

// tokenShapeCase is a corpus case with its golden byte ranges: the ranges
// FindTokens must report, and none for a must_pass case.
type tokenShapeCase struct {
	corpusCase
	Kind    string   `json:"kind"`
	Matches [][2]int `json:"matches"`
	// Class names the kind of lookalike a must_pass case is, and is empty for a
	// positive case.
	Class string `json:"class"`
}

func loadTokenShapes(t *testing.T) []tokenShapeCase {
	t.Helper()
	data, err := os.ReadFile(
		filepath.Join(corpusDir, shapesFile),
	)
	if err != nil {
		t.Fatal(err)
	}
	var cases []tokenShapeCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for i := range cases {
		if err := cases[i].expandAll(); err != nil {
			t.Fatalf("%s: %v", cases[i].Name, err)
		}
	}
	return cases
}

func (c *tokenShapeCase) text(t *testing.T) string {
	t.Helper()
	input, err := c.input()
	if err != nil {
		t.Fatal(err)
	}
	return input
}

func TestTokenShapesFixtureIsLargeEnough(t *testing.T) {
	t.Parallel()
	cases := loadTokenShapes(t)
	counts := map[string]int{}
	seen := map[string]bool{}
	for i := range cases {
		counts[cases[i].Kind]++
		if seen[cases[i].Name] {
			t.Fatalf("duplicate case name %q", cases[i].Name)
		}
		seen[cases[i].Name] = true
		if cases[i].Kind != kindPositive && cases[i].Kind != kindMustPass {
			t.Fatalf("%s: kind %q", cases[i].Name, cases[i].Kind)
		}
	}
	if len(cases) < shapesMinCases || counts[kindPositive] < shapesMinTokens ||
		counts[kindMustPass] == 0 {
		t.Fatalf(
			"%d cases, %v: want %d and %d positive",
			len(cases),
			counts,
			shapesMinCases,
			shapesMinTokens,
		)
	}
}

// lookalikeClasses are the kinds of text that look like a token and are not
// one. Each has at least one must_pass case, so a rule that starts to match a
// class fails a named case.
func lookalikeClasses() []string {
	return []string{
		"hostname", "lb-name", "guid-uuid", "uuid-dashless", "digest", "base64",
		"pod-name", "ulid",
	}
}

func TestTokenShapesHoldEveryLookalikeClass(t *testing.T) {
	t.Parallel()
	held := map[string]int{}
	for _, c := range loadTokenShapes(t) {
		if (c.Kind == kindMustPass) != (c.Class != "") {
			t.Fatalf("%s: kind %q with class %q: only a must_pass case has a class",
				c.Name, c.Kind, c.Class)
		}
		held[c.Class]++
	}
	for _, class := range lookalikeClasses() {
		if held[class] == 0 {
			t.Errorf("no must_pass case of class %q", class)
		}
	}
}

// Every current shape has a positive case: each GitHub token form, a JWT, both
// AWS prefixes and a PEM and a PGP block.
func TestTokenShapesCoverEveryShape(t *testing.T) {
	t.Parallel()
	want := map[string]bool{
		"ghp_": false, "gho_": false, "ghs_": false, "ghu_": false, "github_pat_": false,
		"eyJ": false, "AK" + "IA": false, "AS" + "IA": false, "-----BEGIN RSA PRIVATE KEY": false,
		"-----BEGIN PGP PRIVATE KEY BLOCK": false, "-----BEGIN PRIVATE KEY": false,
	}
	for _, c := range loadTokenShapes(t) {
		input := c.text(t)
		for _, m := range c.Matches {
			for prefix := range want {
				if strings.HasPrefix(input[m[0]:m[1]], prefix) {
					want[prefix] = true
				}
			}
		}
	}
	for prefix, found := range want {
		if !found {
			t.Errorf("no positive case for %q", prefix)
		}
	}
}

func TestTokenShapesMatchTheGoldenRanges(t *testing.T) {
	t.Parallel()
	for _, c := range loadTokenShapes(t) {
		input := c.text(t)
		var got [][2]int
		for _, m := range FindTokens(input) {
			got = append(got, [2]int{m.Start, m.End})
		}
		if !slices.Equal(got, c.Matches) && (len(got) > 0 || len(c.Matches) > 0) {
			t.Errorf("%s (%s): FindTokens gives %v, golden %v", c.Name, c.Kind, got, c.Matches)
		}
		if c.Kind == kindMustPass && len(c.Matches) > 0 {
			t.Errorf("%s: a must_pass case has ranges", c.Name)
		}
	}
}

// The two non-ASCII cases are written with JSON escapes so the fixture stays
// ASCII. They must still decode to the original UTF-8 text.
func TestTokenShapesNonASCIICasesDecodeToTheirText(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"unicode text": "caf\u00e9 \u00fcber na\u00efve \u65e5\u672c\u8a9e \u2028 end",
		"emoji":        "deploy \U0001f680 done",
	}
	seen := 0
	for _, c := range loadTokenShapes(t) {
		text, ok := want[c.Name]
		if !ok {
			continue
		}
		seen++
		if got := c.text(t); got != text {
			t.Errorf("%s: input %q, want %q", c.Name, got, text)
		}
		if c.Expect == nil || *c.Expect != text {
			t.Errorf("%s: expect %v, want %q", c.Name, c.Expect, text)
		}
	}
	if seen != len(want) {
		t.Errorf("found %d of %d non-ASCII cases", seen, len(want))
	}
}
