package redact

import (
	"slices"
	"strings"
	"testing"
)

const (
	nameOAuth      = "oauth"
	nameAuthor     = "author"
	nameAuthority  = "authority"
	nameJWT        = "jwt"
	namePassphrase = "passphrase"
	nameAuth       = "auth"
	nameSlashToken = "a/token"
	valueTrue      = "true"
	valueFalse     = "false"
)

var nameJWTUpper = strings.ToUpper(nameJWT)

func credentialNameForms(name string) []string {
	const v = nameFixture
	return []string{
		name + ": " + v,
		name + "=" + v,
		"log \"" + name + "\": " + v,
		"log \"" + name + "\":\"" + v + "\"",
		"{\"" + name + "\":\"" + v + "\"}",
		"log {\"" + name + "\":\"" + v + "\",\"public\":1}",
		"log {\\\"" + name + "\\\":\\\"" + v + "\\\"}",
	}
}

func checkNameMasked(t *testing.T, r *Redactor, name string) {
	t.Helper()
	for _, input := range credentialNameForms(name) {
		want := r.Redact(input)
		if strings.Contains(want, nameFixture) {
			t.Fatalf("name %q leaks in %q: %q", name, input, want)
		}
		if strings.Contains(input, "public") && !strings.Contains(want, "public") {
			t.Fatalf("name %q lost its sibling in %q: %q", name, input, want)
		}
		checkNestedSpans(t, r, input, [3]string{want, want, want})
		if again := r.Redact(want); again != want {
			t.Fatalf("second pass changed %q: %q", want, again)
		}
		if again := r.RedactDiagnostic(want); again != want {
			t.Fatalf("second diagnostic pass changed %q: %q", want, again)
		}
	}
}

func checkNameReadable(t *testing.T, r *Redactor, name string) {
	t.Helper()
	for _, input := range credentialNameForms(name) {
		checkNestedSpans(t, r, input, [3]string{input, input, input})
	}
}

var newCredentialNames = []string{
	nameJWT, nameJWTUpper, "jwtToken", "JWT_TOKEN", "jwt_secret", namePassphrase, "Passphrase",
	"ssh_passphrase", "currentPassphrase", "session-passphrase", "my.jwt",
	nameOAuth, "OAuth", "fooauth", "noAuth", "SSOAuth", "X-OAuth", "basicauth", "caf\u00e9oauth",
	"caf\u00e9-jwt",
}

var separatedCredentialNames = []string{
	"user password", "my secret", "app:token", nameSlashToken, "$token", "github token",
	"sops:project/API_KEY", "one/TOKEN", "user passphrase", "my jwt", "x oauth",
	"a$secret", "a:b/c d$password", "caf\u00e9 secret", "\u00e9/passphrase",
}

var readableAuthNames = []string{
	nameAuthor, "Author", "AUTHOR", nameAuthority, "authors", "author_name", "author-name",
	"author.name", "author name", "authenticate", "authorized_by", "authentic",
	"authorize", "authorname", "pwd", "sid", "hostname", "user_name",
}

func TestNewCredentialNamesMaskInEveryForm(t *testing.T) {
	r := New(Options{})
	for _, name := range newCredentialNames {
		checkNameMasked(t, r, name)
	}
}

func TestSeparatedCredentialNamesMaskInQuotedForms(t *testing.T) {
	r := New(Options{})
	for _, name := range separatedCredentialNames {
		for _, input := range credentialNameForms(name)[2:] {
			want := r.Redact(input)
			if strings.Contains(want, nameFixture) {
				t.Fatalf("name %q leaks in %q: %q", name, input, want)
			}
			checkNestedSpans(t, r, input, [3]string{want, want, want})
		}
	}
}

func TestSeparatedJSONKeysAreMaskedAfterDecoding(t *testing.T) {
	r := New(Options{})
	for _, input := range []string{
		"{\"user\\tpassword\":\"" + nameFixture + "\"}",
		"{\"user\\u0020password\":\"" + nameFixture + "\"}",
		"{\"a\\u002ftoken\":\"" + nameFixture + "\"}",
		"{\"a\\u003atoken\":\"" + nameFixture + "\"}",
		"{\"a\\u0024token\":\"" + nameFixture + "\"}",
		"log {\"my\\u0020secret\":\"" + nameFixture + "\"}",
		"log {\\\"my\\u0020secret\\\":\\\"" + nameFixture + "\\\"}",
	} {
		want := r.Redact(input)
		if strings.Contains(want, nameFixture) {
			t.Fatalf("separator escape leaks in %q: %q", input, want)
		}
		checkNestedSpans(t, r, input, [3]string{want, want, want})
	}
}

func TestNewNamesOverlapHeadersAndFolds(t *testing.T) {
	r := New(Options{})
	const v = nameFixture
	for _, input := range []string{
		"Cookie: \"oauth\":\"" + v + "\"",
		"{\"oauth\":\"Cookie: " + v + "\"}, \"public\":1",
		"Authorization: \"passphrase\": \"open\r\nBearer " + v + "\r\npublic",
		"\"user password\":\"Authorization: " + v + "\"\r\n  " + v + "\r\npublic",
		"jwt:\r\n  " + v + "\r\npublic",
		"log \"my secret\": \"open\r\nBearer " + v + "\r\npublic",
		"Cookie: a=b; oauth: " + v + "\r\n  " + v + "\r\npublic",
		"log {\\\"a/token\\\":\\\"" + v + "\\\"}\r\n\tBasic " + v,
	} {
		want := [3]string{
			r.Redact(input), r.RedactDiagnostic(input),
			redactWholeStream(NewDiagnosticStream(r), input),
		}
		for _, output := range want[1:] {
			if strings.Contains(output, v) {
				t.Fatalf("overlap leaks in %q: %q", input, output)
			}
		}
		checkNestedSpans(t, r, input, want)
		for _, output := range want {
			if r.Redact(output) != output {
				t.Fatalf("second pass changed %q", output)
			}
		}
	}
}

func TestAuthPrefixedNamesStayReadable(t *testing.T) {
	registered := New(Options{Values: []string{"registeredValue1"}})
	for _, r := range []*Redactor{New(Options{}), registered} {
		for _, name := range readableAuthNames {
			checkNameReadable(t, r, name)
		}
	}
	for _, input := range []string{
		"action: authorize", "{\"action\":\"authorize\"}", "mode=authenticate",
		"{\"author\":\"x\"}", "log {\"author\":\"x\",\"authority\":\"y\"}",
	} {
		checkNestedSpans(t, New(Options{}), input, [3]string{input, input, input})
	}
}

func TestCredentialNameStylesNeverLeak(t *testing.T) {
	r := New(Options{})
	for _, name := range append(append([]string{}, newCredentialNames...), "token", "password", "api_key") {
		for _, styled := range nameStyles(name) {
			if authSuffix(name) && !authSuffix(styled) {
				continue
			}
			checkStyledNameMasked(t, r, styled)
		}
	}
}

func checkStyledNameMasked(t *testing.T, r *Redactor, styled string) {
	t.Helper()
	for _, input := range credentialNameForms(styled) {
		for _, output := range []string{
			r.Redact(input), r.RedactDiagnostic(input),
			redactWholeStream(NewStream(r), input),
			redactWholeStream(NewDiagnosticStream(r), input),
		} {
			if strings.Contains(output, nameFixture) {
				t.Fatalf("styled name %q leaks in %q: %q", styled, input, output)
			}
		}
	}
}

func TestReadableNameStylesStayReadable(t *testing.T) {
	r := New(Options{})
	for _, name := range []string{nameAuthor, nameAuthority, "authors", "author_name", "authenticate"} {
		for _, styled := range nameStyles(name) {
			checkNameReadable(t, r, styled)
		}
	}
}

func nameStyles(name string) []string {
	styles := []string{name, strings.ToUpper(name), strings.ToLower(name)}
	for _, affix := range [][2]string{{"app_", ""}, {"", "_id"}, {"my", ""}, {"", "x"}, {"x-", "-y"}} {
		styles = append(styles, affix[0]+name+affix[1])
	}
	return styles
}

func TestExactCredentialNamesIncludeJWTAndPassphrase(t *testing.T) {
	r := New(Options{})
	for _, name := range []string{nameJWT, nameJWTUpper, namePassphrase, "Passphrase"} {
		if got, ok := r.MaskCredentialField(name); !ok || got != defaultMask {
			t.Fatalf("MaskCredentialField(%q) = %q, %v", name, got, ok)
		}
		if got := r.RedactField(name, nameFixture); got != defaultMask {
			t.Fatalf("RedactField(%q) = %q", name, got)
		}
	}
	for _, name := range []string{"jwt_issuer", nameOAuth, "user password", nameAuthor} {
		if _, ok := r.MaskCredentialField(name); ok {
			t.Fatalf("MaskCredentialField(%q) masks a name that is not exact", name)
		}
	}
}

func TestSanitizeJSONMasksExactJWTAndPassphrase(t *testing.T) {
	data := []byte("{\"jwt\":\"x\",\"passphrase\":\"y\",\"jwt_issuer\":\"z\"}")
	object, ok := New(Options{}).SanitizeJSON(data).(map[string]any)
	if !ok || object[nameJWT] != defaultMask || object[namePassphrase] != defaultMask ||
		object["jwt_issuer"] != "z" {
		t.Fatalf("SanitizeJSON = %#v", object)
	}
}

func TestEnvironmentKeysUseTheSharedMarkerList(t *testing.T) {
	r := New(Options{Environment: []string{
		"APP_JWT=envJwtValue1", "SSH_PASSPHRASE=envPassValue1", "HOME=/home/user1",
	}})
	if got := r.Redact(
		"a envJwtValue1 b envPassValue1 c /home/user1",
	); got != "a *** b *** c /home/user1" {
		t.Fatalf("Redact = %q", got)
	}
}

func TestNewEnvironmentMarkersGuardNonSecrets(t *testing.T) {
	for _, test := range []struct {
		entry string
		mask  bool
	}{
		{"HAS_PASSPHRASE=true", false},
		{"SSH_PASSPHRASE_FILE=/tmp/p", false},
		{"ssh_passphrase_path=/tmp/p", false},
		{"app_jwt_dir=/tmp/p", false},
		{"JWT_TTL=1", false},
		{"APP_JWT=ab", false},
		{"JWT_ENABLED=true", false},
		{"APP_JWT=FaLsE", false},
		{"APP_JWT=NULL", false},
		{"APP_JWT=longvalue123", true},
		{"SSH_PASSPHRASE=hunter22", true},
		{"MY_JWT_SECRET=ab", false},
		{"MY_JWT_SECRET=abcd", true},
		{"CI_AUTH=1", false},
		{"CI_AUTH=abc", false},
		{"CI_AUTH=abcd", true},
		{"API_TOKEN=False", false},
		{"DEVSY_SECRETS_PASSPHRASE_FILE=/tmp/p", true},
		{"custom_jwt_file=1", true},
		{"custom=ab", true},
	} {
		checkEnvironmentValue(t, test.entry, test.mask)
	}
}

func checkEnvironmentValue(t *testing.T, entry string, mask bool) {
	t.Helper()
	_, value, _ := strings.Cut(entry, "=")
	r := New(Options{
		Environment:               []string{entry},
		AdditionalEnvironmentKeys: []string{"CUSTOM_JWT_FILE", "CUSTOM"},
	})
	input := "keep " + value + " here"
	want := input
	if mask {
		want = "keep *** here"
	}
	checkNestedSpans(t, r, input, [3]string{want, want, want})
}

func TestEnvironmentMarkerPartition(t *testing.T) {
	old := []string{
		"PASSWORD", "PASSWD", "TOKEN", "SECRET", "API_KEY", "APIKEY",
		"AUTH", "CREDENTIAL", "PRIVATE_KEY", "ACCESS_KEY",
	}
	if !slices.Equal(unguardedEnvironmentMarkers, old) {
		t.Fatalf("unguarded markers = %v, want %v", unguardedEnvironmentMarkers, old)
	}
	if !slices.Equal(guardedEnvironmentMarkers, []string{"JWT", "PASSPHRASE"}) {
		t.Fatalf("guarded markers = %v", guardedEnvironmentMarkers)
	}
}

func TestBenignNamesThatMaskFailClosed(t *testing.T) {
	r := New(Options{})
	for _, test := range []struct{ name, value string }{
		{nameOAuth, "enabled"},
		{"noauth", valueTrue},
		{"basicauth", valueFalse},
		{"noAuth", valueTrue},
		{"NoClientAuth", valueFalse},
		{"hasPassphrase", valueTrue},
		{"passphrase_locked", valueTrue},
		{"passphrase_available", valueFalse},
		{"jwtPat", valueTrue},
		{"REDACTED_JWT", "placeholder"},
		{"PassphraseFile", "/etc/devsy/passphrase"},
		{"MaxPassphraseFileSize", "1024"},
		{"set-passphrase", valueTrue},
		{"jwt_issuer", "example"},
		{"jwt_expiry", "3600"},
		{"passphrase_prompt", "Enter"},
	} {
		text, want := test.name+": "+test.value, test.name+": ***"
		checkNestedSpans(t, r, text, [3]string{want, want, want})
		doc, wantDoc := "{\""+test.name+"\":\""+test.value+"\"}", "{\""+test.name+"\":\"***\"}"
		checkNestedSpans(t, r, doc, [3]string{wantDoc, wantDoc, wantDoc})
	}
}
