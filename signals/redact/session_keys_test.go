package redact

import (
	"strings"
	"testing"
)

func TestSessionKeys(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	for key, masked := range map[string]bool{
		"session_id": false, "sessionId": false, "session.id": false, "sessions": false,
		"session": false, "session_token": true, "sessionToken": true,
		"session-secret": true, "session_key": true, "session_cookie": true,
	} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			if got := IsCredentialKey(key); got != masked {
				t.Errorf("IsCredentialKey(%q) = %v, want %v", key, got, masked)
			}
			checkSessionJSON(t, r, key, masked)
			checkSessionText(t, r, key, masked)
		})
	}
}

func checkSessionJSON(t *testing.T, r *Redactor, key string, masked bool) {
	t.Helper()
	got := r.Redact(`{"` + key + `":"one two","note":"public"}`)
	if !strings.Contains(got, `"note":"public"`) {
		t.Errorf("JSON key %q: lost context: %q", key, got)
	}
	if kept := strings.Contains(got, "one two"); kept == masked {
		t.Errorf("JSON key %q: masked=%v, output %q", key, masked, got)
	}
}

func checkSessionText(t *testing.T, r *Redactor, key string, masked bool) {
	t.Helper()
	input := key + "=one tail"
	want := input
	if masked {
		want = key + "=*** tail"
	}
	if got := r.Redact(input); got != want {
		t.Errorf("free text %q = %q, want %q", input, got, want)
	}
}
