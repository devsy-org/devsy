package redact

import (
	"slices"
	"testing"
)

func TestSeededOffsetsArePinned(t *testing.T) {
	t.Parallel()
	got := seededOffsets(4097, 3)
	if want := []int{2388, 1605, 194}; !slices.Equal(got, want) {
		t.Fatalf("offsets = %v, want %v", got, want)
	}
}
