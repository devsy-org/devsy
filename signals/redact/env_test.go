package redact

import (
	"strings"
	"testing"
)

// The port=8081 case is a corpus-style property: no registered value may
// reach the output and the named context must stay.
func TestEnvironmentShortValuesDoNotOverMask(t *testing.T) {
	t.Parallel()
	const context = "port=8081 retries=3 debug=1"
	tests := map[string]*Redactor{
		"flag named auth":   New(Options{Environment: []string{"DISABLE_AUTH=1"}}),
		"two byte token":    New(Options{Environment: []string{"API_TOKEN=80", "PASSWORD=81"}}),
		"three byte secret": New(Options{Environment: []string{"SECRET=808"}}),
		"from entries":      FromEntries([]string{"DISABLE_AUTH=1", "PORT=8081", "DEBUG=1", "N=3"}),
		"seven byte name":   FromEntries([]string{"RETRIES=3", "LEVEL=debug=1"}),
	}
	for name, r := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := r.Redact(context); got != context {
				t.Fatalf("Redact = %q, want it unchanged", got)
			}
		})
	}
}

func TestEnvironmentMinimumLengths(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		build  func(entry string) *Redactor
		entry  string
		masked bool
	}{
		{"credential name, 4 bytes", environmentRedactor, "API_TOKEN=abcd", true},
		{"credential name, 3 bytes", environmentRedactor, "API_TOKEN=abc", false},
		{"entries credential name, 4 bytes", entriesRedactor, "DB_PASSWORD=****", true},
		{"entries credential name, 3 bytes", entriesRedactor, "DB_PASSWORD=***", false},
		{"table word, 4 bytes", environmentRedactor, "GITHUB_SESSION_TOKEN=abcd", true},
		{"table word, 3 bytes", environmentRedactor, "GITHUB_SESSION_TOKEN=abc", false},
		{"exact auth, 4 bytes", entriesRedactor, "AUTH=abcd", true},
		{"session id name, 4 bytes", environmentRedactor, "SESSION_ID=abcd", false},
		{"session id entries, 4 bytes", entriesRedactor, "SESSION_ID=abcd", false},
		{"author name, 4 bytes", entriesRedactor, "AUTHOR=abcd", false},
		{"entries other name, 8 bytes", entriesRedactor, "NAME=abcdefgh", true},
		{"entries other name, 7 bytes", entriesRedactor, "NAME=abcdefg", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, value, _ := strings.Cut(test.entry, "=")
			got := test.build(test.entry).Redact("x " + value + " y")
			if masked := !strings.Contains(got, value); masked != test.masked {
				t.Fatalf("Redact = %q, masked = %v, want %v", got, masked, test.masked)
			}
		})
	}
}

func TestEnvironmentAuthSegmentNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		entry string
		want  bool
	}{
		{"github auth", "GITHUB_AUTH=abcd1234", true},
		{"basic auth", "BASIC_AUTH=abcd1234", true},
		{"npm config auth", "NPM_CONFIG_AUTH=abcd1234", true},
		{"auth user", "AUTH_USER=abcd1234", true},
		{"disable auth", "DISABLE_AUTH=abcd1234", true},
		{"dotted segment", "svc.auth.value=abcd1234", true},
		{"lower case", "github_auth=abcd1234", true},
		{"author", "AUTHOR=abcd1234", false},
		{"oauthlib", "OAUTHLIB=abcd1234", false},
		{"authority", "AUTHORITY_NAME=abcd1234", false},
		{"split letters", "GIT_HUBAUTH_X=abcd1234", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, value, _ := strings.Cut(test.entry, "=")
			got := New(Options{Environment: []string{test.entry}}).Redact("x " + value + " y")
			if masked := !strings.Contains(got, value); masked != test.want {
				t.Fatalf("Redact = %q, masked = %v, want %v", got, masked, test.want)
			}
		})
	}
}

func TestEnvironmentAuthSegmentNeedsOrdinaryLength(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		build  func(entry string) *Redactor
		entry  string
		masked bool
	}{
		{"disable auth true", environmentRedactor, "DISABLE_AUTH=true", false},
		{"auth mode none", environmentRedactor, "AUTH_MODE=none", false},
		{"auth enabled true", environmentRedactor, "AUTH_ENABLED=true", false},
		{"entries disable auth true", entriesRedactor, "DISABLE_AUTH=true", false},
		{"github auth 7 bytes", environmentRedactor, "GITHUB_AUTH=abcdefg", false},
		{"github auth 8 bytes", environmentRedactor, "GITHUB_AUTH=abcdefgh", true},
		{"github auth real length", environmentRedactor, "GITHUB_AUTH=ghp-placeholder-value", true},
		{"entries github auth 8 bytes", entriesRedactor, "GITHUB_AUTH=abcdefgh", true},
		{"table word and auth, 4 bytes", environmentRedactor, "AUTH_TOKEN=abcd", true},
		{"table word, 4 bytes", environmentRedactor, "API_TOKEN=abcd", true},
		{"exact auth, 4 bytes", environmentRedactor, "AUTH=abcd", true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, value, _ := strings.Cut(test.entry, "=")
			got := test.build(test.entry).Redact("x " + value + " y")
			if masked := !strings.Contains(got, value); masked != test.masked {
				t.Fatalf("Redact = %q, masked = %v, want %v", got, masked, test.masked)
			}
		})
	}
}

func TestAuthSegmentIsForEnvironmentNamesOnly(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	for _, input := range []string{"github_auth=abcd1234 tail", "auth_user: abcd1234 tail"} {
		if got := r.Redact(input); got != input {
			t.Errorf("Redact(%q) = %q, free text must keep exact auth only", input, got)
		}
	}
}

func TestEnvironmentKeepsLegacyCredentialWords(t *testing.T) {
	t.Parallel()
	for _, word := range []string{
		"PASSWORD", "PASSWD", "TOKEN", "SECRET", "API_KEY", "APIKEY",
		"CREDENTIAL", "PRIVATE_KEY", "ACCESS_KEY",
	} {
		if envMinimum("SVC_"+word+"_X") == 0 || envMinimum(word) == 0 {
			t.Errorf("envMinimum missed %s", word)
		}
	}
}

func environmentRedactor(entry string) *Redactor {
	return New(Options{Environment: []string{entry}})
}

func entriesRedactor(entry string) *Redactor { return FromEntries([]string{entry}) }
