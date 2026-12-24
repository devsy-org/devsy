package redact

import (
	"testing"
)

func TestAssignmentKeepsItsOperator(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	cases := [][2]string{
		{"afterToken := phase\n", "afterToken := ***\n"},
		{"token:=x1\n", "token:=***\n"},
		{"password:=\n", "password:***\n"},
	}
	for _, c := range cases {
		if got := r.Redact(c[0]); got != c[1] {
			t.Errorf("Redact(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}
