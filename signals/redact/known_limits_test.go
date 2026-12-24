package redact

import (
	"testing"
)

// The known limits in the package documentation, pinned so a change to one
// shows up as a failing test and a documentation edit.
func TestKnownLimitsOfQuotedTailsAreAsDocumented(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	if got := r.Redact(`password="ab", "CANARY7z"`); got != `password=***, "CANARY7z"` {
		t.Fatalf("free-text early-closed tail: %q", got)
	}
	member := `{"password":"ab", "a b":"v", "CANARY7z"}`
	if got := r.Redact(member); got != `{"password":***, "a b":"v", "CANARY7z"}` {
		t.Fatalf("a quoted string after a real member is a member: %q", got)
	}
}
