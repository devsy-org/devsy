package redact

import (
	"fmt"
	"hash/fnv"
	"maps"
	"strings"
	"testing"
)

const adversarialSize = 64 << 10

func fillTo(unit string, size int) string {
	return strings.Repeat(unit, size/len(unit)+1)[:size]
}

// budgetRedactor registers random-looking values, built in code, as real
// secrets are. Words from the mixed text would make the matcher walk deep
// partial matches that real secrets do not cause.
func budgetRedactor() *Redactor {
	values := make([]string, 0, 4)
	for _, seed := range []string{"budget-a", "budget-b", "budget-c", "budget-d"} {
		sum := fnv.New64a()
		_, _ = sum.Write([]byte(seed))
		values = append(values, fmt.Sprintf("%016x%016x", sum.Sum64(), sum.Sum64()*31))
	}
	return New(Options{Values: values})
}

// adversarialInputs are shapes that stress each credential rule: runs that
// start a match but never finish it, and runs of many short matches.
func adversarialInputs(size int) map[string]string {
	return map[string]string{
		"key then quote":       fillTo("password=\"a ", size),
		"key then bare":        fillTo("password=a ", size),
		"escaped single quote": fillTo("token='x\\'", size),
		"scheme without at":    fillTo("https://u:p/", size),
		"scheme with at":       fillTo("a://u:p@h/ ", size),
		"only at signs":        fillTo("@", size),
		"bearer colons":        fillTo("bearer:", size),
		"bearer words":         fillTo("Bearer a ", size),
		"basic words":          fillTo("basic AAAAAAAAAAAA ", size),
		"shape prefixes":       fillTo("dvsy_aaaaaaaa ", size),
		"header names":         fillTo("Authorization: ", size),
		"folded header":        fillTo("Authorization:\n\tx\n\ty", size),
		"open brackets":        fillTo("[", size),
		"quotes":               fillTo("\"", size),
		"backslash quotes":     fillTo("\\\"", size),
		"cookie pairs":         fillTo("cookie=a;b ", size),
		"deep then junk":       strings.Repeat("[", 100) + fillTo("\"a\",", size) + "x",
		"nested open objects":  strings.Repeat("{\"a\":", 120) + fillTo("[1,", size) + "x",
		"mixed rules": fillTo(
			"a=b, password: \"x y\" https://a:b@c/d bearer e [1,{\"a\":", size,
		),
	}
}

// documentShapes are JSON-heavy shapes. JSON costs more per byte than plain
// text, so they are checked by scanner work only, not against the time budget.
func documentShapes(size int) map[string]string {
	return map[string]string{
		"many documents":  fillTo("{\"a\":1}", size),
		"many documents2": fillTo("{\"password\":\"x\"}", size),
		"broken brackets": fillTo("[x ", size),
	}
}

func workShapes(size int) map[string]string {
	shapes := adversarialInputs(size)
	maps.Copy(shapes, documentShapes(size))
	return shapes
}

var mixedLines = []string{
	"2026-01-02T03:04:05Z INFO server started listen=:8080 workers=4",
	"request GET /v1/items?page=2 status=200 took=12ms user=alice",
	"the quick brown fox jumps over the lazy dog 0123456789",
	"worker 3 finished batch 1182 in 41ms, next batch queued",
	"cache hit ratio 0.93 over the last 5m window for tenant acme",
	"GET /healthz 200 1ms",
	"reconcile loop took 220ms, 14 objects unchanged, 0 updated",
	"scheduler: 3 pods pending, 12 nodes ready, no action taken",
	`{"level":"info","msg":"synced","count":42,"items":[1,2,3],"nested":{"ok":true}}`,
	"Authorization: Bearer {{placeholder}} for upstream",
	"connect postgres://app:{{placeholder}}@db.internal:5432/app?sslmode=disable",
	"config password={{placeholder}} retries=3 note=plain",
}

var credentialLines = []string{
	"Authorization: Bearer {{placeholder}} for upstream",
	"connect postgres://app:{{placeholder}}@db.internal:5432/app?sslmode=disable",
	"config password={{placeholder}} retries=3 note=plain",
}

// mixedText is mostly plain log lines with an occasional JSON record and
// credential line. Text made only of JSON records or credential lines costs
// more per byte; BenchmarkRedactJSONLines and BenchmarkRedactCredentialLines
// report those.
func mixedText() string {
	return repeatLines(mixedLines)
}

func repeatLines(lines []string) string {
	var out strings.Builder
	for i := 0; out.Len() < 1<<20; i++ {
		out.WriteString(lines[i%len(lines)])
		out.WriteByte('\n')
	}
	return out.String()[:1<<20]
}

func benchmarkRedact(b *testing.B, input string, redact func(*Redactor, string) string) {
	b.Helper()
	r := budgetRedactor()
	b.SetBytes(int64(len(input)))
	b.ResetTimer()
	for range b.N {
		redact(r, input)
	}
}

func redactFull(r *Redactor, text string) string { return r.Redact(text) }

func BenchmarkRedactMixed(b *testing.B) {
	benchmarkRedact(b, mixedText(), redactFull)
}

func BenchmarkRedactJSONLines(b *testing.B) {
	benchmarkRedact(b, repeatLines([]string{mixedLines[8]}), redactFull)
}

func BenchmarkRedactCredentialLines(b *testing.B) {
	benchmarkRedact(b, repeatLines(credentialLines), redactFull)
}

func BenchmarkRedactAdversarial(b *testing.B) {
	for name, input := range adversarialInputs(adversarialSize) {
		b.Run(name, func(b *testing.B) {
			benchmarkRedact(b, input, redactFull)
		})
	}
}
