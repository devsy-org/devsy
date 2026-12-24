package redact

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/devsy-org/devsy/signals/redact/internal/credwords"
)

// credentialTable is the word table shared with other languages, in the forms
// the matchers use.
type credentialTable struct {
	// keyMarkers are normalized words a key may contain.
	keyMarkers []string
	// segmentKeys are normalized words matched only as a whole segment of a
	// key, or as the end of its last segment.
	segmentKeys []string
	// exactKeys are normalized words a key must equal.
	exactKeys []string
	// flagKeys are normalized words that mark a --flag name only.
	flagKeys []string
}

type credentialWordsFile struct {
	Rule  string   `json:"rule"`
	Words []string `json:"words"`
	// Segments lists words from Words that match as a segment only.
	Segments []string `json:"segments"`
	Exact    []string `json:"exact"`
	Flags    []string `json:"flags"`
}

// wordTable is immutable and parsed once, because the key rules are plain
// functions with no receiver to hold it.
//
//nolint:gochecknoglobals // read-only table built once from the embedded file
var wordTable = mustLoadCredentialWords()

func mustLoadCredentialWords() credentialTable {
	var file credentialWordsFile
	decoder := json.NewDecoder(bytes.NewReader(credwords.Table))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		panic("redact: credential_words.json: " + err.Error())
	}
	return newCredentialTable(file)
}

// newCredentialTable puts each word in one list: a segment word is not also a
// substring marker.
func newCredentialTable(file credentialWordsFile) credentialTable {
	segments := uniqueSorted(file.Segments, normalizeKey)
	markers := slices.DeleteFunc(uniqueSorted(file.Words, normalizeKey), func(word string) bool {
		return slices.Contains(segments, word)
	})
	return credentialTable{
		keyMarkers:  markers,
		segmentKeys: segments,
		exactKeys:   uniqueSorted(file.Exact, normalizeKey),
		flagKeys:    uniqueSorted(file.Flags, normalizeKey),
	}
}

func uniqueSorted(words []string, normalize func(string) string) []string {
	out := make([]string, 0, len(words))
	for _, word := range words {
		if normalize != nil {
			word = normalize(word)
		}
		out = append(out, word)
	}
	slices.Sort(out)
	return slices.Compact(out)
}
