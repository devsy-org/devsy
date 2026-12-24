package envelope

import (
	"errors"
	"reflect"
	"testing"
)

// maxSharedSliceVisits bounds the values the walk visits in a shared slice
// record before the budget check fails. A shared slice is charged its
// remembered size on a repeat visit, so the walk stops after 33 visits here;
// with the memo lost for slices it makes about 21,800.
const maxSharedSliceVisits = 100

// Slice walks allocate nothing, so allocations cannot show a lost slice memo.
// The checker counts every value it visits, which measures the work without a
// clock and without depending on how errors are wrapped.
func TestSharedSlicesAreNotWalkedAgain(t *testing.T) {
	t.Parallel()
	checks := dataChecks{seen: make(map[dataVisit]int), remaining: maxRecordBytes}
	err := checks.valueErr(reflect.ValueOf(sharedSlices(18)), 2)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("got %v, want ErrTooLarge", err)
	}
	if checks.visits > maxSharedSliceVisits {
		t.Errorf("walk visited %d values in shared slices, want at most %d",
			checks.visits, maxSharedSliceVisits)
	}
}

func sharedSlices(levels int) any {
	var node any = "leaf"
	for range levels {
		node = []any{node, node}
	}
	return node
}
