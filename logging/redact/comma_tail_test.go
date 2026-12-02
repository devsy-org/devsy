package redact

import (
	"strings"
	"testing"
)

func TestCommaTailKeepsDeepSiblingFramed(t *testing.T) {
	r := New(Options{})
	for _, separator := range []string{",", ",\t ", " \t, \t"} {
		sibling := separator + escapeLevels(`"public":"readable"`, 2)
		checkFramedMaskFeedback(t, r, `log "token":`, sibling)
	}
}

func TestFieldDelimiterAcrossFastPrefix(t *testing.T) {
	for _, offset := range []int{63, 64, 65} {
		prefix := strings.Repeat("a", offset)
		for _, tail := range []string{":=", "=:", ""} {
			want := strings.IndexAny(prefix+tail, ":=")
			if got := nextFieldDelimiter(prefix + tail); got != want {
				t.Errorf(
					"delimiter for offset %d and tail %q: got %d, want %d",
					offset,
					tail,
					got,
					want,
				)
			}
		}
	}
}

func BenchmarkRedactCommaTail(b *testing.B) {
	const member = `"token":"fixture",`
	const sibling = `"public":"readable",`
	tests := []struct {
		name string
		unit string
	}{
		{"Compact", member + sibling},
		{"Space", member + " " + sibling},
		{"MixedSpace", member + "\t  " + sibling},
		{"DenseSpace", member + " "},
		{"DenseMixedSpace", member + "\t  "},
		{"DeepSibling", member + " " + escapeLevels(sibling, 2)},
		{"Sparse", member + " " + strings.Repeat("x", (4<<20)-len(member)-1)},
	}
	for _, test := range tests {
		b.Run(test.name, func(b *testing.B) {
			input := "log " + strings.Repeat(test.unit, (4<<20)/len(test.unit))
			r := New(Options{})
			b.ReportAllocs()
			b.SetBytes(int64(len(input)))
			b.ResetTimer()
			for range b.N {
				r.Redact(input)
			}
		})
	}
}
