package redact

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

const (
	sharedCorpusDir = corpusDir + "/testdata"
	corpusValueMode = "value"
)

// corpusRunners maps a mode to the function that produces the output for a case.
var corpusRunners = map[string]func(*testing.T, *corpusCase, *Redactor, string) string{
	"redact":        runRedactMode,
	"diagnostic":    runDiagnosticMode,
	"stream":        runStreamMode,
	"stream_plain":  runStreamMode,
	corpusValueMode: runValueMode,
	tokenWord:       runCorpusToken,
	"attr":          runAttrMode,
}

func (c *corpusCase) redactor() *Redactor {
	env := make([]string, 0, len(c.Env))
	for key, value := range c.Env {
		env = append(env, key+"="+value)
	}
	slices.Sort(env)
	return New(Options{Values: c.Registered, Environment: env})
}

func loadCorpus(t *testing.T) map[string][]corpusCase {
	t.Helper()
	root, err := os.OpenRoot(sharedCorpusDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	files, err := fs.Glob(root.FS(), "*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no corpus files in %s: %v", sharedCorpusDir, err)
	}
	corpus := make(map[string][]corpusCase, len(files))
	for _, file := range files {
		corpus[file] = readCorpusCases(t, root, file)
	}
	return corpus
}

func readCorpusCases(t *testing.T, root *os.Root, file string) []corpusCase {
	t.Helper()
	data, err := root.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var cases []corpusCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	if len(cases) == 0 {
		t.Fatalf("%s has no cases", file)
	}
	return cases
}

func TestCorpus(t *testing.T) {
	t.Parallel()
	corpus := loadCorpus(t)
	for _, file := range slices.Sorted(maps.Keys(corpus)) {
		cases := corpus[file]
		for i := range cases {
			c := &cases[i]
			t.Run(file+"/"+c.Name, func(t *testing.T) {
				t.Parallel()
				runCorpusCase(t, c)
			})
		}
	}
}

func runCorpusCase(t *testing.T, c *corpusCase) {
	t.Helper()
	if err := c.expandAll(); err != nil {
		t.Fatal(err)
	}
	input, err := c.input()
	if err != nil {
		t.Fatal(err)
	}
	if c.ExpectInput {
		if c.Expect != nil {
			t.Fatal("expect and expect_input are mutually exclusive")
		}
		c.Expect = &input
	}
	mode := c.Mode
	if mode == "" {
		mode = "redact"
	}
	run, ok := corpusRunners[mode]
	if !ok {
		t.Fatalf("unknown mode %q", mode)
	}
	output := run(t, c, c.redactor(), input)
	checkCorpusOutput(t, c, output)
}

func checkCorpusOutput(t *testing.T, c *corpusCase, output string) {
	t.Helper()
	checkCorpusByteOutput(t, c, output)
	if len(c.MustNotContain) != 0 {
		checkCorpusCanaries(t, c.MustNotContain, output)
	}
	for _, want := range c.MustContain {
		if !strings.Contains(output, want) {
			t.Errorf("output lost %q\noutput: %s", want, clip(output))
		}
	}
	for _, want := range c.MustAppearOnce {
		if count := strings.Count(output, want); count != 1 {
			t.Errorf("output contains %q %d times, want once", want, count)
		}
	}
	checkCorpusShape(t, c, output)
}

func checkCorpusCanaries(t *testing.T, canaries []string, output string) {
	t.Helper()
	percentNormalized := lowerPercent(output)
	for _, canary := range canaries {
		if form := corpusCanaryMatch(output, percentNormalized, canary); form != "" {
			t.Errorf("canary %q leaked as %q\noutput: %s", canary, form, clip(output))
		}
	}
}

func checkCorpusShape(t *testing.T, c *corpusCase, output string) {
	t.Helper()
	if c.Expect != nil && output != *c.Expect {
		t.Errorf("output = %q, want %q", clip(output), clip(*c.Expect))
	}
	if !corpusPrefixMatches(c.ExpectPrefix, output) {
		t.Errorf("output prefix = %q, want %q", clip(output), clip(*c.ExpectPrefix))
	}
	if c.ValidJSON && !json.Valid([]byte(output)) {
		t.Errorf("output is not valid JSON: %s", clip(output))
	}
}

func corpusPrefixMatches(expected *string, output string) bool {
	return expected == nil || strings.HasPrefix(output, *expected)
}

func TestCorpusMaskedPrefix(t *testing.T) {
	t.Parallel()
	prefix := "***\n***\ncap marker\n"
	if !corpusPrefixMatches(&prefix, prefix+"public after the cap\n") {
		t.Error("masked output with public suffix did not match")
	}
	if corpusPrefixMatches(&prefix, "***\nsynthetic body\ncap marker\npublic after the cap\n") {
		t.Error("accepted a body line before the cap marker")
	}
}

func runRedactMode(_ *testing.T, _ *corpusCase, r *Redactor, input string) string {
	return r.Redact(input)
}

func runDiagnosticMode(_ *testing.T, _ *corpusCase, r *Redactor, input string) string {
	diagnostic := *r
	diagnostic.foldedHeaders = true
	return diagnostic.Redact(input)
}

func runStreamMode(t *testing.T, c *corpusCase, r *Redactor, input string) string {
	t.Helper()
	newStream := func() *chunkStream {
		return newCorpusStream(t, r, c.Mode == "stream")
	}
	reference := streamOutput(newStream(), []string{input})
	for _, offsets := range splitPlans(c, len(input)) {
		got := streamOutput(newStream(), chunksAt(input, offsets))
		if got != reference {
			t.Fatalf("split %v changed the output\nwhole: %s\nsplit: %s",
				offsets, clip(reference), clip(got))
		}
	}
	return reference
}

func newCorpusStream(t *testing.T, r *Redactor, diagnostic bool) *chunkStream {
	t.Helper()
	if len(r.values) != 0 {
		stream := openStream(r)
		stream.base.foldedHeaders = diagnostic
		return stream
	}
	open := newCheckedStream
	if diagnostic {
		open = newDiagnosticStream
	}
	stream, err := open(r)
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

func chunksAt(data string, offsets []int) []string {
	cuts := slices.Clone(offsets)
	slices.Sort(cuts)
	var chunks []string
	last := 0
	for _, cut := range cuts {
		if cut > last && cut < len(data) {
			chunks = append(chunks, data[last:cut])
			last = cut
		}
	}
	return append(chunks, data[last:])
}

func splitPlans(c *corpusCase, size int) [][]int {
	plans := slices.Clone(c.Splits)
	if c.AllSplits && size <= exhaustiveLimit {
		for cut := 1; cut < size; cut++ {
			plans = append(plans, []int{cut})
		}
		return plans
	}
	if c.AllSplits {
		for _, cut := range seededOffsets(size, seededSplitCount) {
			plans = append(plans, []int{cut})
		}
	}
	return plans
}

func runCorpusToken(_ *testing.T, _ *corpusCase, _ *Redactor, text string) string {
	var out strings.Builder
	last := 0
	for _, span := range FindTokens(text) {
		out.WriteString(text[last:span.Start])
		out.WriteString(defaultMask)
		last = span.End
	}
	out.WriteString(text[last:])
	return out.String()
}

func TestEveryCredentialWordHasCorpusCase(t *testing.T) {
	t.Parallel()
	table := readWordsFile(t)
	names := corpusCaseNames(t)
	for _, word := range append(slices.Clone(table.Words), table.Exact...) {
		if !names["credential word "+word] {
			t.Errorf("no corpus case for key word %s", word)
		}
	}
	for _, word := range append(slices.Clone(table.Words), table.Exact...) {
		if !names["credential free text word "+word] {
			t.Errorf("no corpus case for free text word %s", word)
		}
	}
}

func TestEveryFlagWordHasCorpusCase(t *testing.T) {
	t.Parallel()
	table := readWordsFile(t)
	names := corpusCaseNames(t)
	for _, word := range table.Flags {
		if !names["credential flag word "+word] {
			t.Errorf("no corpus case for flag word %s", word)
		}
	}
}

func corpusCaseNames(t *testing.T) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	for _, cases := range loadCorpus(t) {
		for _, c := range cases {
			names[c.Name] = true
		}
	}
	return names
}
