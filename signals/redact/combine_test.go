package redact

import "testing"

const hiddenMask = "[hidden]"

func TestCombineKeepsSharedMask(t *testing.T) {
	t.Parallel()
	first := New(Options{Values: []string{"alpha-value"}, Mask: hiddenMask})
	second := New(Options{Values: []string{"beta-value"}, Mask: hiddenMask})
	got := Combine(first, nil, second).Redact("alpha-value beta-value")
	if want := "[hidden] [hidden]"; got != want {
		t.Fatalf("Combine Redact = %q, want %q", got, want)
	}
	if got := Combine(first).Redact("alpha-value"); got != hiddenMask {
		t.Fatalf("single input lost its mask: %q", got)
	}
}

func TestCombineMixedMasksUseDefault(t *testing.T) {
	t.Parallel()
	first := New(Options{Values: []string{"alpha-value"}, Mask: hiddenMask})
	second := New(Options{Values: []string{"beta-value"}})
	got := Combine(first, second).Redact("alpha-value beta-value")
	if want := "*** ***"; got != want {
		t.Fatalf("Combine Redact = %q, want %q", got, want)
	}
}
