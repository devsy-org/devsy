package diagnosticredact

import (
	"fmt"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/logging/redact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDiagnosticInlineRecords(t *testing.T) {
	const fixture = "synthetic-field-fixture"
	r := redact.FromEntries(nil)
	for _, test := range []struct{ name, input, want string }{
		{
			name:  "two records with a public separator",
			input: `notice [{"detail":{"Cookie":"` + fixture + `"}}] then {"X-Api-Key":"` + fixture + `"} done`,
			want:  `notice [{"detail":{"Cookie":"***"}}] then {"X-Api-Key":"***"} done`,
		},
		{
			name:  "quoted text in a multiline document",
			input: "notice {\r\n" + `  "details":{"note":"a \"quoted\" word"}` + "\r\n} done\r\npublic",
			want:  "notice {\r\n" + `  "details":{"note":"a \"quoted\" word"}` + "\r\n} done\r\npublic",
		},
		{
			name:  "numeric member retains closing delimiter",
			input: `notice {"Cookie":42} done`,
			want:  `notice {"Cookie":"***"} done`,
		},
		{
			name:  "ordinary bracketed text beside a document",
			input: `notice [1, 2 workers] {phase} {"status":"ok"} done`,
			want:  `notice [1, 2 workers] {phase} {"status":"ok"} done`,
		},
		{
			name:  "incomplete record before an ordinary line",
			input: "notice {\"detail\":\r\npublic",
			want:  "notice ***\r\npublic",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, Records(r, test.input))
			assert.Equal(t, test.want, Record(r, test.input))
		})
	}
}

func TestDiagnosticHeadersUseSharedFieldPolicy(t *testing.T) {
	r := redact.FromEntries(nil)
	for _, name := range []string{
		"Authorization", "Proxy-Authorization", "Cookie", "Set-Cookie", "Cookie2",
		"Set-Cookie2", "X-Api-Key", "X-Auth-Token", "X-Amz-Security-Token",
	} {
		t.Run(name, func(t *testing.T) {
			name := strings.ToLower(name)
			_, sensitive := r.MaskCredentialField(name)
			require.True(t, sensitive)
			for _, newline := range []string{"\n", "\r", "\r\n"} {
				assertDiagnosticForms(t, r, name, newline)
			}
		})
	}
}

func assertDiagnosticForms(t *testing.T, r *redact.Redactor, name, newline string) {
	t.Helper()
	const fixture = "synthetic-header-value"
	const suffix = "public diagnostic"
	header := name + ": " + fixture + newline + "\t" + fixture + newline + suffix
	quoted := `"` + name + `": ` + fixture + newline + suffix
	inline := `notice {"` + name + `":"` + fixture + `"} done`
	for _, apply := range []func(*redact.Redactor, string) string{Records, Record} {
		assert.Equal(t, name+": ***"+newline+suffix, apply(r, header))
		assert.Equal(t, `"`+name+`": ***`+newline+suffix, apply(r, quoted))
		assert.Equal(t, `notice {"`+name+`":"***"} done`, apply(r, inline))
	}
}

func TestDiagnosticContainerInsideFoldedHeaderValue(t *testing.T) {
	r := redact.FromEntries(nil)
	const value = "Cookie: {\"status\":\"fixture\"} text in the header\r\n\tfolded text\r\npublic tail"
	assert.Equal(t, "Cookie: ***\r\npublic tail", Records(r, value))
}

func TestDiagnosticMalformedRecordsMaskMembersAndKeepPublicTail(t *testing.T) {
	r := redact.New(redact.Options{Values: []string{"synthetic-registered-value"}})
	const fixture = "synthetic-member-value"
	const tail = "public diagnostic"
	for _, parts := range cartesian(
		[]string{"", "notice "},
		[]string{`{123,`, `[abc,`, `{"public",`, `["synthetic-registered-value",`, `[{123,`},
		[]string{"\n", "\r\n"},
		[]string{"", "  "},
		[]string{"", "]", "}"},
	) {
		prefix, opener, eol, indent, closer := parts[0], parts[1], parts[2], parts[3], parts[4]
		raw := prefix + opener + eol + indent + `"Cookie": "` + fixture + `"` + closer + eol + tail
		for _, apply := range []func(*redact.Redactor, string) string{Records, Record} {
			output := apply(r, raw)
			assert.NotContains(t, output, fixture)
			assert.True(t, strings.HasSuffix(output, tail),
				"prefix %q, opener %q, closer %q", prefix, opener, closer)
		}
	}
}

func TestDiagnosticMalformedDepthPreservesFollowingRecord(t *testing.T) {
	r := redact.FromEntries(nil)
	depth := maxStructuredRecordDepth + 1
	raw := "notice " + strings.Repeat("[", depth) + "0" + strings.Repeat("]", depth) + "\r\npublic"
	for _, apply := range []func(*redact.Redactor, string) string{Records, Record} {
		assert.Equal(t, "notice ***\r\npublic", apply(r, raw))
	}
}

func TestDiagnosticKeepsLineAfterRegisteredProse(t *testing.T) {
	r := redact.New(redact.Options{Values: []string{"synthetic-registered-value"}})
	const input = "[worker-synthetic-registered-value: connecting\r\npublic tail"
	const want = "[worker-***: connecting\r\npublic tail"
	assert.Equal(t, want, Records(r, input))
	assert.Equal(t, want, Record(r, input))
}

func TestDiagnosticRecordsKeepPublicURLAndHeaderBoundary(t *testing.T) {
	r := redact.FromEntries(nil)
	const url = "https://public@docs.example.test/example"
	assert.Equal(t, url+"\nX-Auth-Token: ***\npublic tail",
		Records(r, url+"\nX-Auth-Token: fixture\npublic tail"))
}

func TestDiagnosticMasksBareMemberAfterClosedRecord(t *testing.T) {
	const fixture = "synthetic-member-value"
	const member = `"Cookie":"` + fixture + `"`
	const raw = `{"status":"ready"} ` + member
	for _, r := range []*redact.Redactor{
		redact.FromEntries(nil),
		redact.New(redact.Options{Values: []string{fixture}}),
	} {
		for _, apply := range []func(*redact.Redactor, string) string{Records, Record} {
			assert.NotContains(t, apply(r, raw), fixture)
			assert.NotContains(t, apply(r, member), fixture)
		}
	}
}

func TestDiagnosticParseBudgetMasksTheRemainingInput(t *testing.T) {
	r := redact.FromEntries(nil)
	const segment = `{"status":"ready"} `
	const tail = `{"Cookie":"synthetic-over-budget-value"} public diagnostic after budget`
	count := maxStructuredParseBytes / minStructuredParseCharge
	for _, apply := range []func(*redact.Redactor, string) string{Records, Record} {
		assert.Equal(t, "notice "+segment+"public diagnostic",
			apply(r, "notice "+segment+"public diagnostic"))
		out := apply(r, "notice "+strings.Repeat(segment, count)+tail)
		assert.True(t, strings.HasPrefix(out, "notice "+segment))
		assert.True(t, strings.HasSuffix(out, r.Mask()))
		assert.NotContains(t, out, "synthetic-over-budget-value")
		assert.NotContains(t, out, "public diagnostic after budget")
		assert.Less(t, strings.Count(out, segment), count)
	}
}

// Each complete scalar can reach both shared sanitizers, at 8 passes each.
const completeScalarCap = (2 << 20) / 16

func TestTruncatedCandidateMasksRemainderWithAllowanceLeft(t *testing.T) {
	r := redact.FromEntries(nil)
	m := newRecordMasker(r, 0)
	m.parse.remaining = 1025
	value := "public prefix [1" + strings.Repeat("2", 600) + `, "synthetic-ambiguous-continuation"]`
	got := m.maskRecords(value)
	assert.Equal(t, "public prefix "+r.Mask(), got)
}

func TestRecordChargesRepeatedFinalJSONPasses(t *testing.T) {
	r := redact.FromEntries(nil)
	for _, delta := range []int{-1, 0, 1} {
		value := strings.Repeat("7", completeScalarCap+delta)
		want := value
		if delta > 0 {
			want = r.Mask()
		}
		got := Record(r, value)
		assert.True(
			t, got == want, "delta %d produced %d bytes, want %d", delta, len(got), len(want),
		)
	}
	assert.Equal(t, r.Mask(), Record(r, strings.Repeat("7", (2<<20)+1)))
}

func BenchmarkRecordParseAllowance(b *testing.B) {
	r := redact.New(redact.Options{Values: []string{"synthetic-nonmatching-value"}})
	for _, tc := range []struct {
		name string
		size int
	}{
		{"Below", completeScalarCap - 1},
		{"At", completeScalarCap},
		{"Above", completeScalarCap + 1},
	} {
		b.Run(tc.name, func(b *testing.B) {
			value := strings.Repeat("7", tc.size)
			b.ReportAllocs()
			b.SetBytes(int64(tc.size))
			for b.Loop() {
				Record(r, value)
			}
		})
	}
}

func TestDiagnosticDecodesJSONStringAfterSameLineRecord(t *testing.T) {
	r := redact.FromEntries(nil)
	const input = `{"status":"ready"} "Cookie\u003a synthetic-decoded-field" public tail`
	for _, apply := range []func(*redact.Redactor, string) string{Records, Record} {
		out := apply(r, input)
		assert.NotContains(t, out, "synthetic-decoded-field")
		assert.Contains(t, out, `{"status":"ready"}`)
		assert.Contains(t, out, "public tail")
	}
}

func TestDiagnosticOversizedFieldPreservesIndependentRecords(t *testing.T) {
	r := redact.FromEntries(nil)
	const fixture = "synthetic-oversized-field"
	value := strings.Repeat("z", maxStructuredRecordBytes) + fixture
	for _, eol := range []string{"\n", "\r", "\r\n"} {
		prefix := "public head" + eol
		suffix := eol + "public detail" + eol + `{"status":"ready"}` + " public tail"
		for _, fold := range []string{"\t", "Bearer "} {
			input := prefix + "Cookie: " + value + eol + fold + fixture + suffix
			for _, apply := range []func(*redact.Redactor, string) string{Records, Record} {
				out := apply(r, input)
				assert.NotContains(t, out, fixture)
				assert.Equal(t, prefix+r.Mask()+suffix, out)
			}
		}
	}
}

func TestDiagnosticBraceRunKeepsTheLastObjectCandidate(t *testing.T) {
	r := redact.FromEntries(nil)
	const fixture = "synthetic-last-object-value"
	prefix := "notice " + strings.Repeat("{", 100)
	input := prefix + `{"Cookie":"` + fixture + `"} public`
	assert.Equal(t, prefix+`{"Cookie":"***"} public`, Records(r, input))
}

func TestMaskedScalarEndRecognizesMarkerThroughWindow(t *testing.T) {
	const marker = "5678"
	const prefix = "1234"
	const tail = ", next"
	for _, window := range []int{len(prefix), len(prefix) + 1, len(prefix) + len(marker)} {
		got, ok := maskedScalarEnd(prefix+marker+tail, marker, window)
		if window == len(prefix) {
			assert.False(t, ok)
			continue
		}
		require.True(t, ok)
		assert.Equal(t, tail, got)
	}
}

func BenchmarkDiagnosticInlineRecords(b *testing.B) {
	r := redact.FromEntries(nil)
	for _, size := range []int{128 << 10, 1 << 20, 4 << 20} {
		for name, build := range map[string]func(int) string{
			"open_brackets": func(n int) string { return "note " + strings.Repeat("{", n) },
			"quote_run":     func(n int) string { return "note " + strings.Repeat(`"`, n) },
			"mixed_inline": func(n int) string {
				const segment = `note {"status":"ok"} `
				return strings.Repeat(segment, n/len(segment))
			},
		} {
			b.Run(fmt.Sprintf("%s/%d", name, size), func(b *testing.B) {
				raw := build(size)
				benchmarkDiagnosticMask(b, raw, r)
			})
		}
	}
}

func benchmarkDiagnosticMask(b *testing.B, raw string, r *redact.Redactor) {
	for name, mask := range map[string]func(*redact.Redactor, string) string{
		"multi_record": Records, "complete_input": Record,
	} {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(raw)))
			b.ReportAllocs()
			for b.Loop() {
				_ = mask(r, raw)
			}
		})
	}
}

func BenchmarkMaskedScalarEnd(b *testing.B) {
	marker := strings.Repeat("1", 4096) + "2"
	for _, size := range []int{8 << 10, 32 << 10, 64 << 10} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			raw := strings.Repeat("1", size) + marker + ","
			b.SetBytes(int64(len(raw)))
			b.ReportAllocs()
			for b.Loop() {
				_, _ = maskedScalarEnd(raw, marker, size+1)
			}
		})
	}
}
