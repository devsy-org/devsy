package redact

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const wordsFilePath = "../fixtures/redact/credential_words.json"

var wordPattern = regexp.MustCompile(`^[A-Z]+(_[A-Z]+)*$`)

type wordsFile struct {
	Rule     string   `json:"rule"`
	Words    []string `json:"words"`
	Segments []string `json:"segments"`
	Exact    []string `json:"exact"`
	Flags    []string `json:"flags"`
}

// Words the key rule and the free-text rule matched before they shared a
// table. Every one must still be covered.
var (
	legacyKeyWords = strings.Fields(
		"password passwd secret token apikey credential privatekey accesskey authorization bearer cookie",
	)
	legacyTextWords = strings.Fields(
		"password passwd secret token api_key api-key apikey credential private_key " +
			"private-key privatekey access_key access-key accesskey bearer",
	)
	requiredWords = strings.Fields(
		"PASSWORD PASSWD TOKEN SECRET API_KEY APIKEY AUTH CREDENTIAL PRIVATE_KEY ACCESS_KEY " +
			"COOKIE BEARER SESSION_TOKEN SESSION_SECRET SESSION_KEY SESSION_COOKIE",
	)
)

func readWordsFile(t *testing.T) wordsFile {
	t.Helper()
	data, err := os.ReadFile(wordsFilePath)
	if err != nil {
		t.Fatal(err)
	}
	var table wordsFile
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&table); err != nil {
		t.Fatal(err)
	}
	return table
}

func checkWordList(t *testing.T, name string, list []string) {
	t.Helper()
	seen := map[string]bool{}
	for _, word := range list {
		if !wordPattern.MatchString(word) || seen[word] {
			t.Errorf("%s: bad or repeated word %q", name, word)
		}
		seen[word] = true
	}
}

func TestCredentialWordsShape(t *testing.T) {
	t.Parallel()
	table := readWordsFile(t)
	if table.Rule == "" {
		t.Error("rule is empty")
	}
	checkWordList(t, "words", table.Words)
	checkWordList(t, "exact", table.Exact)
	checkWordList(t, "flags", table.Flags)
	checkWordList(t, "segments", table.Segments)
	for _, word := range table.Segments {
		if !slices.Contains(table.Words, word) || strings.Contains(word, "_") {
			t.Errorf("segment word %q must be one word listed in words", word)
		}
	}
	for _, word := range requiredWords {
		if !slices.Contains(table.Words, word) && !slices.Contains(table.Exact, word) {
			t.Errorf("required word %s is missing", word)
		}
	}
}

func coveredBy(legacy string, words []string) bool {
	return slices.ContainsFunc(words, func(word string) bool {
		return strings.Contains(normalizeKey(legacy), normalizeKey(word))
	})
}

func TestCredentialWordsCoverLegacyWords(t *testing.T) {
	t.Parallel()
	table := readWordsFile(t)
	for _, legacy := range legacyKeyWords {
		if !coveredBy(legacy, table.Words) {
			t.Errorf("key word %q is not covered", legacy)
		}
	}
	for _, legacy := range legacyTextWords {
		if !coveredBy(legacy, table.Words) {
			t.Errorf("text word %q is not covered", legacy)
		}
	}
}

func TestLegacyCredentialWordsStillMatch(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	for _, legacy := range legacyTextWords {
		if got := r.Redact(legacy + "=one tail"); got != legacy+"=*** tail" {
			t.Errorf("Redact(%q=...) = %q", legacy, got)
		}
	}
	for _, legacy := range legacyKeyWords {
		if !credentialKey("svc_" + legacy + "_x") {
			t.Errorf("credentialKey missed %q", legacy)
		}
	}
	if !credentialKey("auth") || credentialKey("author") {
		t.Error("auth must match only as a whole key")
	}
}

func TestFlagWordsAreNotKeyWords(t *testing.T) {
	t.Parallel()
	for _, word := range []string{"pass", "pwd", "PWD", "Pass"} {
		if credentialKey(word) || !flagWord(word) || envMinimum(word) > 0 {
			t.Errorf("%q must be a flag word and nothing else", word)
		}
	}
	for _, word := range []string{"passw", "passthrough", "compass"} {
		if flagWord(word) {
			t.Errorf("flagWord(%q) must be an exact match", word)
		}
	}
}

func TestCredentialWordsMatchGoTable(t *testing.T) {
	t.Parallel()
	table := readWordsFile(t)
	want := newCredentialTable(credentialWordsFile{
		Words: table.Words, Segments: table.Segments, Exact: table.Exact, Flags: table.Flags,
	})
	if !slices.Equal(wordTable.keyMarkers, want.keyMarkers) ||
		!slices.Equal(wordTable.segmentKeys, want.segmentKeys) ||
		!slices.Equal(wordTable.exactKeys, want.exactKeys) ||
		!slices.Equal(wordTable.flagKeys, want.flagKeys) {
		t.Errorf("embedded table %+v differs from the file, want %+v", wordTable, want)
	}
}
