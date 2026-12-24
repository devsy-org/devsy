package redact

import "testing"

func FuzzRedactFields(f *testing.F) {
	fuzzFieldPath(f, func(r *Redactor, input string, _ uint64) { r.Redact(input) })
}

func FuzzRedactDiagnosticFields(f *testing.F) {
	fuzzFieldPath(f, func(r *Redactor, input string, _ uint64) { r.RedactDiagnostic(input) })
}

func FuzzStreamFields(f *testing.F) {
	fuzzFieldPath(f, func(r *Redactor, input string, split uint64) {
		fuzzStreamChunks(NewStream(r), input, split)
	})
}

func FuzzDiagnosticStreamFields(f *testing.F) {
	fuzzFieldPath(f, func(r *Redactor, input string, split uint64) {
		fuzzStreamChunks(NewDiagnosticStream(r), input, split)
	})
}

func FuzzSanitizeJSONFields(f *testing.F) {
	f.Add(`{"token":"fixture","public":[1,true]}`, uint64(547))
	f.Add(`[{"passphrase":"fixture","nested":{"jwt":"value"}},"readable"]`, uint64(547))
	fuzzFieldPath(f, func(r *Redactor, input string, _ uint64) { r.SanitizeJSON([]byte(input)) })
}

func fuzzFieldPath(f *testing.F, redact func(*Redactor, string, uint64)) {
	f.Helper()
	for _, seed := range []string{
		`log {"pass\u002eword":"value","public":1}`,
		`log {"\uD801\uDC00_token":"value","public":1}`,
		`log {"tok\uDC00\uD801en":"value"}`,
		"msg \"tok\xffen\":\"value\"",
		"log {\"user password\":\"value\",\"a/token\":\"v\"}\noauth: v\njwt=v passphrase: v",
		"HTTP_AUTHORIZATION:\r\nBearer fixture\r\npublic",
		"msg " + escapeLevels(`"Authorization":"open\"`, 6) + "\r\nBearer fixture",
		"msg \"token\":***, " + escapeLevels(`"public":"value"`, 6),
		`log {"pass\tphrase":"value"}`,
		"\"jwt\":\"password: value\"\r\n  fixture\r\npublic",
	} {
		f.Add(seed, uint64(547))
	}
	r := New(Options{Values: []string{"registered", "joined\r\nfixture"}})
	f.Fuzz(func(_ *testing.T, input string, split uint64) {
		redact(r, input, split)
	})
}

func fuzzStreamChunks(stream *Stream, input string, split uint64) {
	for input != "" {
		split = split*6364136223846793005 + 1
		width := min(len(input), 1+int(split>>60))
		stream.RedactChunk(input[:width])
		input = input[width:]
	}
	stream.Flush()
}
