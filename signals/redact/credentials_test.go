package redact

import "testing"

func TestCredentialKey(t *testing.T) {
	t.Parallel()
	for key, want := range map[string]bool{
		"Authorization": true, "X-Authorization": true, "x-api-key": true, "apiKey": true,
		"client_secret": true, "db.password": true, "Set-Cookie": true, "auth": true,
		"author": false, "request_id": false, "user": false, "path": false,
	} {
		if got := credentialKey(key); got != want {
			t.Errorf("credentialKey(%q) = %v, want %v", key, got, want)
		}
	}
}

func TestKeyValueFreeText(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	for _, test := range []struct{ input, want string }{
		{"password=one&next=1", "password=***&next=1"},
		{"password=\"one two\" tail", "password=*** tail"},
		{"token='it\\'s two' tail", "token=*** tail"},
		{"failed:password=abc ok", "failed:password=*** ok"},
		{"bearer:abc ok", "bearer:*** ok"},
		{"basic validation failed", "basic validation failed"},
		{"pwd=/reports/summary", "pwd=/reports/summary"},
	} {
		if got := r.Redact(test.input); got != test.want {
			t.Errorf("Redact(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}
