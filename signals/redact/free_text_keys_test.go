package redact

import "testing"

func TestFreeTextKeyShapes(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	for _, test := range []struct{ name, input, want string }{
		{"upper snake key", "SECRET_KEY=one tail", "SECRET_KEY=*** tail"},
		{"camel case key", "secretKey: one tail", "secretKey: *** tail"},
		{"key ending in a word", "session_cookie=one tail", "session_cookie=*** tail"},
		{"flag then value", "--password one tail", "--password *** tail"},
		{"flag with equals", "--password=one tail", "--password=*** tail"},
		{"flag then flag", "--password --verbose tail", "--password --verbose tail"},
		{"flag that is no credential", "--author ann tail", "--author ann tail"},
		{"flag with quoted value", "--password \"one two\" tail", "--password *** tail"},
		{"sql dsn", "app:one@tcp(db:3306)/x tail", "***@tcp(db:3306)/x tail"},
		{"sql dsn without password", "app@tcp(db:3306)/x tail", "app@tcp(db:3306)/x tail"},
		{"boundary colon", "failed:password=one ok", "failed:password=*** ok"},
		{"dotted key", "cfg.token=one ok", "cfg.token=*** ok"},
		{"bare cookie", "cookie=one", "cookie=***"},
		{"key inside a value", "x=token=one ok", "x=token=*** ok"},
		{"quoted with space", `password="one two" tail`, "password=*** tail"},
		{"escaped quote", `token='it\'s two' tail`, "token=*** tail"},
		{"dsn then key", "app:one@tcp(h:1)/d password='a b' tail", "***@tcp(h:1)/d password=*** tail"},
		{"key then dsn", "password='a b' app:one@tcp(h:1)/d tail", "password=*** ***@tcp(h:1)/d tail"},
		{"author is kept", "author=ann tail", "author=ann tail"},
	} {
		if got := r.Redact(test.input); got != test.want {
			t.Errorf("%s: Redact(%q) = %q, want %q", test.name, test.input, got, test.want)
		}
	}
}
