package diagnosticredact

import (
	"fmt"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/logging/redact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const registeredFixture = "synthetic-registered-value"

func TestDiagnosticInlineRecords(t *testing.T) {
	const fixture = "synthetic-field-fixture"
	r := redact.FromEntries(nil)
	for _, test := range []struct{ name, input, want string }{
		{
			name:  "two records with a public separator",
			input: `notice [{"detail":{"Cookie":"` + fixture + `"}}] then {"X-Api-Key":"` + fixture + `"} done`,
			want:  "notice ***",
		},
		{
			name:  "quoted text in a multiline document",
			input: "notice {\r\n" + `  "details":{"note":"a \"quoted\" word"}` + "\r\n} done\r\npublic",
			want:  "notice {\r\n" + `  "details":{"note":"a \"quoted\" word"}` + "\r\n} done\r\npublic",
		},
		{
			name:  "numeric sensitive member",
			input: `notice {"Cookie":42} done`,
			want:  "notice ***",
		},
		{
			name:  "ordinary bracketed text beside a document",
			input: `notice [1, 2 workers] {phase} {"status":"ok"} done`,
			want:  `notice [1, 2 workers] {phase} {"status":"ok"} done`,
		},
		{
			name:  "incomplete record before an ordinary line",
			input: "notice {\"detail\":\r\npublic",
			want:  "notice {\"detail\":\r\npublic",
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
		assert.Equal(t, "notice ***", apply(r, inline))
	}
}

func TestDiagnosticContainerInsideFoldedHeaderValue(t *testing.T) {
	r := redact.FromEntries(nil)
	const value = "Cookie: {\"status\":\"fixture\"} text in the header\r\n\tfolded text\r\npublic tail"
	assert.Equal(t, r.Mask(), Records(r, value))
}

func TestDiagnosticMalformedRecordsMaskMembersThroughCaptureEnd(t *testing.T) {
	r := redact.New(redact.Options{Values: []string{registeredFixture}})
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
			assert.False(t, strings.HasSuffix(output, tail),
				"prefix %q, opener %q, closer %q", prefix, opener, closer)
		}
	}
}

func TestDiagnosticMalformedDepthPreservesFollowingRecord(t *testing.T) {
	r := redact.FromEntries(nil)
	depth := 10_001
	raw := "notice " + strings.Repeat("[", depth) + "0" + strings.Repeat("]", depth) + "\r\npublic"
	for _, apply := range []func(*redact.Redactor, string) string{Records, Record} {
		assert.Equal(t, raw, apply(r, raw))
	}
}

func TestDiagnosticRegisteredProseUsesMainFallback(t *testing.T) {
	r := redact.New(redact.Options{Values: []string{registeredFixture}})
	const input = "[worker-synthetic-registered-value: connecting\r\npublic tail"
	assert.Equal(t, mainRecords(r, input), Records(r, input))
	assert.Equal(t, mainRecord(r, input), Record(r, input))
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

func TestDiagnosticOpaqueTailUsesOriginalLabels(t *testing.T) {
	const canary = "synthetic-opaque-tail-value"
	for _, input := range []string{
		`notice {"\u0043oOkIe": "` + canary + `"} public`,
		`notice {\"X-Auth-Token\": \"` + canary + `\"} public`,
		"notice {\n\"Cookie\"\r\n:\n" + canary + "\npublic",
		"notice {\"Cookie\": [\nunsafe argument\n" + canary + "\npublic",
		`notice {"` + strings.Repeat("x", labelProbeBytes) + `Token": "` + canary + `"}`,
	} {
		r := redact.New(redact.Options{Values: []string{"Cookie"}})
		for _, mask := range []maskRecord{Record, Records} {
			assert.Equal(t, "notice "+r.Mask(), mask(r, input))
			assert.Equal(t, "public", mask(r, "public"))
		}
	}
}

func TestDiagnosticMasksAmbiguousLabelSeparators(t *testing.T) {
	const canary = "synthetic-escaped-separator-cookie"
	r := redact.FromEntries(nil)
	for _, separator := range []string{
		`\u0020:`, `\t:`, `\n:`, `\u0009:`, `\u003a`, `\\t:`, `\\u003d`, `\q:`, `!:`, `],:`,
	} {
		raw := `notice {"msg":"Cookie` + separator + ` ` + canary + `"} public`
		assert.Equal(t, "notice "+r.Mask(), Record(r, raw), "separator %q", separator)
		assert.Equal(t, "notice "+r.Mask(), Records(r, raw), "separator %q", separator)
	}
}

func TestOpaqueTailDoesNotKeepOverlappingPrefix(t *testing.T) {
	const canary = "synthetic-prefix-value"
	for _, raw := range []string{
		"Cookie: " + canary + ` {"status":"ok"}`,
		"https://user:" + canary + `{"Cookie":"inside"}@example.test`,
		"prefix " + canary + `{"Cookie":"inside"}`,
	} {
		r := redact.New(redact.Options{Values: []string{canary + "{"}})
		assert.Equal(t, r.Mask(), Record(r, raw))
		assert.Equal(t, r.Mask(), Records(r, raw))
	}
}

func TestDiagnosticUsesMainForLabelFreeRecords(t *testing.T) {
	r := redact.New(redact.Options{Values: []string{registeredFixture}})
	for _, input := range []string{
		`download progress: 100%`,
		`note {"state":"ready"} public suffix`,
		`note {"state":"progress\t: ready"} public suffix`,
		`note {"state":` + "\npublic suffix",
		"[worker-synthetic-registered-value: connecting\r\npublic suffix",
		"note " + strings.Repeat("ready\n", 20_000) + "status: ok",
	} {
		assert.Equal(t, mainRecord(r, input), Record(r, input))
		assert.Equal(t, mainRecords(r, input), Records(r, input))
	}
}

func TestDiagnosticCleanProgressBeforeJSON(t *testing.T) {
	r := redact.FromEntries(nil)
	for _, size := range []int{64, 512} {
		input := strings.Repeat("a", size) + " phase: complete\n" + `{"status":"ok"}`
		for _, mask := range []maskRecord{Record, Records} {
			assert.Equal(t, input, mask(r, input), "progress width %d", size)
		}
	}
}

func TestDiagnosticKeepsQuoteFreeMultilineBeforeWideLabel(t *testing.T) {
	r := redact.FromEntries(nil)
	input := strings.Repeat("ready\r\n", 64) + "status: ok"
	for _, mask := range []maskRecord{Record, Records} {
		assert.Equal(t, input, mask(r, input))
	}
}

func TestDiagnosticLongLabelBoundaryRemainsFailClosed(t *testing.T) {
	const canary = "synthetic-long-label-cookie"
	r := redact.FromEntries(nil)
	for _, label := range []string{
		strings.Repeat("a", 512) + " Cookie",
		strings.Repeat("a", 512) + ` Cookie\t`,
		`"Cookie ` + strings.Repeat("a ", 512) + `end"`,
		"Cookie" + strings.Repeat(" ", 512),
	} {
		input := "notice {" + label + `: "` + canary + `"}`
		assert.Equal(t, "notice "+r.Mask(), Record(r, input))
		assert.Equal(t, "notice "+r.Mask(), Records(r, input))
	}
}

func TestDiagnosticWideWindowNeedsProvenBareBoundary(t *testing.T) {
	const canary = "synthetic-ambiguous-boundary-value"
	const suffix = " phase"
	r := redact.FromEntries(nil)
	for _, tc := range []struct {
		name, before, edge string
	}{
		{"open quote before window", `"`, ""},
		{"escaped quote across window edge", `\`, `"`},
		{"backslash run across window edge", `\\`, `\\`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			padding := strings.Repeat("a", labelProbeBytes-len(tc.edge)-len(suffix))
			input := "notice {" + tc.before + tc.edge + padding + suffix + ": " + canary
			assert.Equal(t, "notice "+r.Mask(), Record(r, input))
			assert.Equal(t, "notice "+r.Mask(), Records(r, input))
		})
	}
}

func TestDiagnosticWideLabelKeepsUncertainSuffixWithoutOpener(t *testing.T) {
	r := redact.FromEntries(nil)
	raw := `note "` + strings.Repeat("a", labelProbeBytes) + " Cookie!: synthetic-uncertain-value"
	assert.Equal(t, r.Mask(), Record(r, raw))
	assert.Equal(t, r.Mask(), Records(r, raw))
}

func TestDiagnosticClippedPunctuationNeedsProvenBoundary(t *testing.T) {
	r := redact.FromEntries(nil)
	tail := `"` + strings.Repeat("a", labelProbeBytes) + `, phase: synthetic-ambiguous-value`
	for _, mask := range []maskRecord{Record, Records} {
		assert.Equal(t, "notice "+r.Mask(), mask(r, "notice {"+tail))
		assert.Equal(t, r.Mask(), mask(r, "notice "+tail))
	}
}

func TestDiagnosticCleanQuotedJSONNeedsProvenBoundary(t *testing.T) {
	r := redact.FromEntries(nil)
	const public = `notice {"status":"said \"ok\""} `
	for _, mask := range []maskRecord{Record, Records} {
		assert.Equal(t, public, mask(r, public))
		assert.Equal(t, "notice "+r.Mask(), mask(r, strings.Repeat(public, 32)))
	}
}

func TestDiagnosticClippedPunctuationRejectsAmbiguousPrefixes(t *testing.T) {
	r := redact.FromEntries(nil)
	for _, tc := range []struct{ name, prefix string }{
		{"open quote across LF", "\"previous\n\""},
		{"open quote across CR", "\"previous\r\""},
		{"open quote across CRLF", "\"previous\r\n\""},
		{"apostrophe", `don't open "quoted prose'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			padding := strings.Repeat("a", labelProbeBytes)
			input := tc.prefix + padding + ", phase: synthetic-ambiguous-value"
			for _, mask := range []maskRecord{Record, Records} {
				assert.Equal(t, r.Mask(), mask(r, input))
			}
		})
	}
}

func TestDiagnosticMasksUnclassifiedTextHeaders(t *testing.T) {
	const canary = "synthetic-line-credential"
	for _, input := range []string{
		"Cookie: ready\nCookie\n: " + canary,
		`Cookie\u003a ` + canary,
	} {
		r := redact.FromEntries(nil)
		assert.Equal(t, r.Mask(), Record(r, input))
		assert.Equal(t, r.Mask(), Records(r, input))
	}
}

func TestDiagnosticPolicyDoesNotDependOnTheConfiguredMask(t *testing.T) {
	const marker = "diagnostic label probe"
	r := redact.New(redact.Options{Mask: marker})
	const input = `notice {"Cookie":"synthetic-configured-mask-cookie"} public`
	assert.Equal(t, "notice "+marker, Record(r, input))
	assert.Equal(t, "notice "+marker, Records(r, input))
}

func TestDiagnosticDropsPrefixThatCouldBeAReplacement(t *testing.T) {
	r := redact.New(redact.Options{Mask: "edge", Values: []string{"edge{"}})
	const input = `notice edge{"Cookie":"synthetic-cross-cut-cookie"}`
	assert.Equal(t, r.Mask(), Record(r, input))
	assert.Equal(t, r.Mask(), Records(r, input))
}

func TestDiagnosticDecodesJSONStringAfterSameLineRecord(t *testing.T) {
	r := redact.FromEntries(nil)
	const input = `{"status":"ready"} "Cookie\u003a synthetic-decoded-field" public tail`
	for _, apply := range []func(*redact.Redactor, string) string{Records, Record} {
		out := apply(r, input)
		assert.NotContains(t, out, "synthetic-decoded-field")
		assert.NotContains(t, out, "public tail")
	}
}

func TestDiagnosticOversizedSensitiveFieldMasksTheSpan(t *testing.T) {
	r := redact.FromEntries(nil)
	const fixture = "synthetic-oversized-field"
	value := strings.Repeat("z", (64<<10)) + fixture
	for _, eol := range []string{"\n", "\r", "\r\n"} {
		prefix := "public head" + eol
		suffix := eol + "public detail" + eol + `{"status":"ready"}` + " public tail"
		for _, fold := range []string{"\t", "Bearer "} {
			input := prefix + "Cookie: " + value + eol + fold + fixture + suffix
			for _, apply := range []func(*redact.Redactor, string) string{Records, Record} {
				out := apply(r, input)
				assert.NotContains(t, out, fixture)
				assert.Equal(t, r.Mask(), out)
			}
		}
	}
}

func TestDiagnosticBraceRunKeepsTheLastObjectCandidate(t *testing.T) {
	r := redact.FromEntries(nil)
	const fixture = "synthetic-last-object-value"
	prefix := "notice " + strings.Repeat("{", 100)
	input := prefix + `{"Cookie":"` + fixture + `"} public`
	assert.Equal(t, "notice ***", Records(r, input))
}

func BenchmarkDiagnosticInlineRecords(b *testing.B) {
	r := redact.New(redact.Options{Values: []string{"synthetic-benchmark-value"}})
	for _, size := range []int{1 << 20, 2 << 20, 4 << 20} {
		for name, build := range map[string]func(int) string{
			"clean_line":    func(n int) string { return "note " + strings.Repeat("ok ", n/3) },
			"open_brackets": func(n int) string { return "note " + strings.Repeat("{", n) },
			"quote_run":     func(n int) string { return "note " + strings.Repeat(`"`, n) },
			"mixed_inline": func(n int) string {
				const segment = `note {"status":"ok"} `
				return strings.Repeat(segment, n/len(segment))
			},
			"dense_labels": func(n int) string {
				const segment = `[ a=1,b=2,c=3,d=4 ] `
				return "note " + strings.Repeat(segment, n/len(segment))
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
	b.Helper()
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
