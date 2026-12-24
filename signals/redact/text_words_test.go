package redact

import (
	"strings"
	"testing"
)

const (
	tokenMasked       = tokenWord + " ***"
	quotedTokenMasked = tokenWord + ` "***" tail`
)

type wordCase struct {
	name, input, want string
}

func runWordCases(t *testing.T, cases []wordCase) {
	t.Helper()
	r := New(Options{})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := r.Redact(c.input); got != c.want {
				t.Fatalf("Redact(%q) = %q, want %q", c.input, got, c.want)
			}
		})
	}
}

func TestSecretSetValueIsMasked(t *testing.T) {
	t.Parallel()
	runWordCases(t, []wordCase{
		{
			"space form",
			"devsy secret set X --value hunter2xyz-UNREG",
			"devsy secret set X --value ***",
		},
		{
			"equals form",
			"devsy secret set X --value=hunter2xyz-UNREG",
			"devsy secret set X --value=***",
		},
		{
			"pro command",
			"devsy pro secret set X --value hunter2xyz-UNREG",
			"devsy pro secret set X --value ***",
		},
		{"quoted value", "devsy secret set X --value 'a b c'", "devsy secret set X --value ***"},
		{
			"case and blanks",
			"Secret  Set X --value hunter2xyz-UNREG --global",
			"Secret  Set X --value *** --global",
		},
		{
			"flag before value",
			"devsy secret set --global X --value hunter2xyz-UNREG",
			"devsy secret set --global X --value ***",
		},
		{
			"two flags",
			"secret set A --value one-v1 --value=two-v2",
			"secret set A --value *** --value=***",
		},
		{
			"second line only",
			"secret set A\nother --value keep-me",
			"secret set A\nother --value keep-me",
		},
	})
}

func TestFlagMatcherCaseVariants(t *testing.T) {
	t.Parallel()
	const value = "Value"
	names := []string{
		keyPassword, "passphrase", "PaSs", "PwD", tokenWord, "secret", "api-key",
		"access-token", "client-secret", "private-key", "AuTh", "psk",
	}
	r := New(Options{})
	for _, name := range names {
		for _, dashes := range []string{"-", "--"} {
			checkFlagCases(t, r, "run "+dashes, name)
		}
	}
	for _, command := range flagLetterCases("Secret Set") {
		checkFlagCases(t, r, command+" name --", value)
	}
	for _, name := range []string{"verbose", "output", "Author", value, "pwdx"} {
		for _, spelling := range flagLetterCases(name) {
			input := "run --" + spelling + " keep-this tail"
			if got := r.Redact(input); got != input {
				t.Errorf("ordinary flag %q changed to %q", spelling, got)
			}
		}
	}
}

func flagLetterCases(name string) []string {
	name = strings.ToLower(name)
	upper, mixed := strings.ToUpper(name), []byte(name)
	for i := 0; i < len(mixed); i += 2 {
		mixed[i] = upper[i]
	}
	return []string{name, upper, upper[:1] + name[1:], string(mixed)}
}

func checkFlagCases(t *testing.T, r *Redactor, prefix, name string) {
	t.Helper()
	for _, spelling := range flagLetterCases(name) {
		for _, separator := range []string{" ", "="} {
			start := prefix + spelling + separator
			want := start + defaultMask + " tail"
			if got := r.Redact(start + "sample-value-123 tail"); got != want {
				t.Errorf("%q: got %q, want %q", start, got, want)
			}
		}
	}
}

func TestSecretSetRuleStaysScoped(t *testing.T) {
	t.Parallel()
	runWordCases(t, []wordCase{
		{
			"value outside secret set",
			"devsy env set REGION --value us-east-1",
			"devsy env set REGION --value us-east-1",
		},
		{"bare value flag", "--value us-east-1", "--value us-east-1"},
		{"value equals flag", "--value=us-east-1", "--value=us-east-1"},
		{
			"secrets plural",
			"devsy secrets set X --value v1v2v3v4",
			"devsy secrets set X --value v1v2v3v4",
		},
		{"set word only", "secret setup X --value v1v2v3v4", "secret setup X --value v1v2v3v4"},
		{"no value", "devsy secret set X --value", "devsy secret set X --value"},
		{"next flag", "devsy secret set X --value --global", "devsy secret set X --value --global"},
		{
			"longer flag",
			"devsy secret set X --value-from file.txt",
			"devsy secret set X --value-from file.txt",
		},
		{
			"positional value",
			"devsy secret set X hunter2xyz-UNREG",
			"devsy secret set X hunter2xyz-UNREG",
		},
		{"prose", "retry secret set or use env delete", "retry secret set or use env delete"},
	})
}

func TestTokenWordValueIsMasked(t *testing.T) {
	t.Parallel()
	runWordCases(t, []wordCase{
		{"plain", "token hunter2xyz-UNREG", tokenMasked},
		{"capitalized", "Token hunter2xyz-UNREG", "Token ***"},
		{"upper", "TOKEN hunter2xyz-UNREG", "TOKEN ***"},
		{"in a sentence", "the token abc12345678 was issued", "the token *** was issued"},
		{"eight bytes", "token abcdefg1", tokenMasked},
		{"tab", "token\thunter2xyz-UNREG", "token\t***"},
		{"stops at quote", "say 'token abc12345678' now", "say 'token ***' now"},
		{"stops at comma", "token abc12345678, next", "token ***, next"},
		{"after a rejected candidate", "token token hunter2xyz", "token token ***"},
		{"double quoted", "token \"canary-aaaa1111\" tail", quotedTokenMasked},
		{"single quoted", "token 'canary-aaaa1111' tail", "token '***' tail"},
		{"quoted with blank", "token \"canary aaaa1111\"", "token \"***\""},
		{"id with letter", "token abc12345", tokenMasked},
		{"date lookalike without separator", "token 20241125abc", tokenMasked},
		{"not a full timestamp", "token 2024T10:00:00Z", tokenMasked},
	})
}

func TestTokenWordQuoteBinding(t *testing.T) {
	t.Parallel()
	runWordCases(t, []wordCase{
		{"escaped double quote", `token "sample1\"sample2" tail`, quotedTokenMasked},
		{"escaped single quote", `token 'sample1\'sample2' tail`, `token '***' tail`},
		{"escaped backslash", `token "sample123\\" tail`, quotedTokenMasked},
		{"unclosed at EOF", `token "sample123`, `token "***`},
		{"unclosed at line end", "token 'sample123\r\nnext", "token '***\r\nnext"},
		{"incomplete escape", `token "sample123\`, `token "***\`},
	})
}

func TestTokenWordRuleKeepsProse(t *testing.T) {
	t.Parallel()
	runWordCases(t, []wordCase{
		{"short", "token abc", "token abc"},
		{"seven bytes with digit", "token abc1234", "token abc1234"},
		{"no digit", "token provider", "token provider"},
		{"long without digit", "token providers-and-more", "token providers-and-more"},
		{"prose", "host token lookup failed", "host token lookup failed"},
		{"plural", "tokens abcdefgh1", "tokens abcdefgh1"},
		{"prefixed word", "access_token abcdefgh1", "access_token abcdefgh1"},
		{"suffixed word", "tokenizer abcdefgh1", "tokenizer abcdefgh1"},
		{"no blank", "token:", "token:"},
		{"nothing after", tokenWord, tokenWord},
		{"quoted digits only", "token \"12345678\"", "token \"12345678\""},
		{"quoted date", "token \"2024-11-25T10:00:00Z\"", "token \"2024-11-25T10:00:00Z\""},
		{"quoted short", "token \"ab12\"", "token \"ab12\""},
		{"empty quotes", "token \"\" tail", "token \"\" tail"},
		{"comma then value", "token,canary-aaaa1111", "token,canary-aaaa1111"},
		{
			"timestamp",
			"Refreshed token 2024-11-25T10:00:00Z ok",
			"Refreshed token 2024-11-25T10:00:00Z ok",
		},
		{"date with slash", "token 2024/11/25-abc ok", "token 2024/11/25-abc ok"},
		{
			"digits only",
			"Invalid token 12345678 at position 3",
			"Invalid token 12345678 at position 3",
		},
		{"large number", "prompt token 15000000 total", "prompt token 15000000 total"},
		{"letters only", "token abcdefghij", "token abcdefghij"},
		{"already masked", tokenMasked, tokenMasked},
	})
}

func TestFlagWordsMaskTheirValue(t *testing.T) {
	t.Parallel()
	runWordCases(t, []wordCase{
		{"pass", "run --pass hunter2xyz-UNREG --user bob", "run --pass *** --user bob"},
		{"pwd", "run --pwd hunter2xyz-UNREG --user bob", "run --pwd *** --user bob"},
		{"upper case", "run --PASS hunter2xyz-UNREG", "run --PASS ***"},
		{"pass equals", "run --pass=hunter2xyz-UNREG --user bob", "run --pass=*** --user bob"},
		{"pwd equals", "run --pwd=hunter2xyz-UNREG --user bob", "run --pwd=*** --user bob"},
		{"quoted equals", "run --pwd='a b' tail", "run --pwd=*** tail"},
		{"short password flag", "run --passwd hunter2xyz-UNREG", "run --passwd ***"},
		{"password", "run --password hunter2xyz-UNREG", "run --password ***"},
		{
			"password equals",
			"run --password=placeholder-value --user bob",
			"run --password=*** --user bob",
		},
		{"password file", "run --password-file /etc/x", "run --password-file ***"},
	})
}

func TestFlagWordsAreWholeWords(t *testing.T) {
	t.Parallel()
	runWordCases(t, []wordCase{
		{"pass through", "run --pass-through hunter2xyz1", "run --pass-through hunter2xyz1"},
		{"passthrough", "run --passthrough hunter2xyz1", "run --passthrough hunter2xyz1"},
		{"compass", "run --compass north-12", "run --compass north-12"},
		{"next flag", "run --pass --verbose", "run --pass --verbose"},
		{"no value", "run --pwd", "run --pwd"},
		{"equals without value", "run --pwd= tail", "run --pwd= tail"},
		{"single dash", "run -pass hunter2xyz1", "run -pass ***"},
		{"port flag", "ssh -p 2222 host", "ssh -p 2222 host"},
		{"parents flag", "mkdir -p a/b", "mkdir -p a/b"},
		{"password key stays", "pwd=/home/user", "pwd=/home/user"},
		{"pass key stays", "pass: ok", "pass: ok"},
	})
}
