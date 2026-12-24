package redact

import (
	"strings"
	"testing"
)

const (
	streamPEMCapTag  = "*** [private key block passed 64 KiB: later lines are not masked as a block]"
	streamPEMOpenTag = "*** [unterminated private key block]"
)

func TestStreamPEMBlockFollowsChunks(t *testing.T) {
	t.Parallel()
	for _, eol := range []string{"\n", "\r", "\r\n"} {
		input := strings.Join([]string{
			"prefix " + pemBeginRSA, "{\"note\":[", "", "-----END EC PRIVATE KEY-----",
			pemBeginRSA, "fake-key-body", pemEndRSA + " suffix", "after", "",
		}, eol)
		want := strings.Join([]string{
			"prefix ***",
			defaultMask,
			defaultMask,
			defaultMask,
			defaultMask,
			defaultMask,
			"*** suffix",
			"after",
			"",
		}, eol)
		assertPEMAtSplits(t, input, want)
	}
}

func TestStreamPEMCapResumesOnNextLine(t *testing.T) {
	t.Parallel()
	const limit = 64 * 1024
	for _, tail := range []string{"\n", "\r", "\r\n"} {
		body := strings.Repeat("x", limit-len(tail))
		input := pemBeginRSA + "\r\n" + body + tail
		want := "***\r\n***" + tail + streamPEMCapTag + "\n"
		assertPEMNearCuts(t, input, want, len(input))
		assertPEMNearCuts(t, input+"after\n"+pemBeginRSA+"\nmore", want+
			"after\n***\n***\n"+streamPEMOpenTag, len(input), len(input)+len("after\n"))
	}
}

func TestStreamPEMCapAtFlushWithoutLineBreak(t *testing.T) {
	t.Parallel()
	input := pemBeginRSA + "\n" + strings.Repeat("x", 64*1024)
	assertPEMNearCuts(t, input, "***\n***\n"+streamPEMCapTag, len(input))
}

func TestStreamPEMCapNeverSplitsCRLF(t *testing.T) {
	t.Parallel()
	input := pemBeginRSA + "\r\n" + strings.Repeat("x", 64*1024-1) + "\r\n"
	want := "***\r\n***\r\n" + streamPEMCapTag + "\n"
	assertPEMNearCuts(t, input, want, len(input))
	assertPEMNearCuts(t, input+"after\n", want+"after\n", len(input))
}

func TestStreamPEMCapDoesNotCountBeginCRLF(t *testing.T) {
	t.Parallel()
	input := pemBeginRSA + "\r\n" + strings.Repeat("x", 64*1024-2) + "\n" + pemEndRSA + "\n"
	assertPEMNearCuts(t, input, "***\r\n***\n***\n", len(pemBeginRSA), len(input)-len(pemEndRSA)-1)
}

func TestStreamPEMOpenAndCloseOnOverlongLines(t *testing.T) {
	t.Parallel()
	padding := strings.Repeat("x", 64*1024)
	input := padding + pemBeginRSA + "\nbody\n" + padding + pemEndRSA + "\npublic\n"
	assertPEMNearCuts(
		t,
		input,
		"***\n***\n***\npublic\n",
		len(padding),
		len(input)-len("\npublic\n"),
	)
}

func TestStreamPEMSeparatesBodyFromJSONRecords(t *testing.T) {
	t.Parallel()
	assertPEMAtSplits(t,
		"{\"note\":\""+pemBeginRSA+"\"}\nbody\n"+pemEndRSA+"\n{\"note\":\n\"safe\"}\n",
		"{\"note\":\"***\"}\n***\n***\n{\"note\":\n\"safe\"}\n")
	assertPEMAtSplits(t,
		"[0,\n\""+pemBeginRSA+"\",\n\"body\",\n"+pemEndRSA+"\n{\"note\":\n\"safe\"}\n",
		"***\n***\n***\n{\"note\":\n\"safe\"}\n")
}

func TestStreamPEMEndTailContinuesRecord(t *testing.T) {
	t.Parallel()
	for _, eol := range lineEndings {
		prefix := pemBeginRSA + eol + "example body" + eol
		head := pemEndRSA + " {" + eol
		tail := `"note": "public"}` + eol
		wantPrefix := "***" + eol + "***" + eol
		wantTail := "*** {" + eol + tail
		stream := openStream(nil)
		if got := stream.RedactChunk(prefix + head); got != wantPrefix {
			t.Fatalf("tail emitted before record completed: %q", got)
		}
		if got := stream.RedactChunk(tail) + stream.Flush(); got != wantTail {
			t.Fatalf("tail record output: got %q, want %q", got, wantTail)
		}
		assertPEMAtSplits(t, prefix+head+tail, wantPrefix+wantTail)
	}
}

func TestStreamPEMEndTailRecoversAtPhysicalLine(t *testing.T) {
	t.Parallel()
	const next = "{\n\"note\": \"public\"}\n"
	input := pemBeginRSA + "\n" + pemEndRSA + " {\n" + next
	assertPEMAtSplits(t, input, "***\n*** {\n"+next)
}

func TestStreamPEMLongEndTailContinuesRecord(t *testing.T) {
	t.Parallel()
	for _, chars := range []int{streamLineLimit - len(pemEndRSA) - 2, streamLineLimit} {
		prefix := pemBeginRSA + "\n"
		padding := strings.Repeat("x", chars)
		head := padding + pemEndRSA + " {\n"
		tail := "\"note\": \"public\"}\nafter\n"
		input := prefix + head + tail
		assertPEMNearCuts(t, input, "***\n***\nafter\n",
			len(prefix)+len(padding), len(prefix)+len(head), len(prefix)+streamLineLimit)
	}
}

func TestStreamPEMEndCannotExposeHeaderValue(t *testing.T) {
	t.Parallel()
	const canary = "synthetic-header-value"
	end := "Authorization: Bearer " + pemEndRSA + " " + canary
	if strings.Contains((*Redactor)(nil).Redact(end), canary) {
		t.Fatal("one-shot redaction did not mask the fixture")
	}
	assertPEMAtSplits(t, pemBeginRSA+"\nbody\n"+end+"\npublic\n", "***\n***\n***\npublic\n")
	assertPEMAtSplits(t, pemBeginRSA+"\nbody\n"+pemEndRSA+" password="+canary+" public\n",
		"***\n***\n*** password=*** public\n")
}

func TestStreamPEMDecodesJSONMarkers(t *testing.T) {
	t.Parallel()
	const begin = `{"note":"\u002d\u002d\u002d\u002d\u0042EGIN RSA PRIVATE KEY-----"}`
	const end = `{"note":"-----\u0045ND RSA PRIVATE KEY-----"}`
	assertPEMAtSplits(t, begin+"\nbody\n"+pemEndRSA+"\npublic\n",
		"{\"note\":\"***\"}\n***\n***\npublic\n")
	assertPEMAtSplits(t, pemBeginRSA+"\nbody\n"+end+"\npublic\n",
		"***\n***\n***\npublic\n")
}

func TestStreamPEMDecodesLongJSONMarkers(t *testing.T) {
	t.Parallel()
	prefix := `{"padding":"` + strings.Repeat("x", 64*1024) + `","note":"`
	begin := prefix + `-----\u0042EGIN F\u00d6O PRIVATE KEY-----"}`
	end := prefix + `-----\u0045ND FÖO PRIVATE KEY-----"}`
	input := begin + "\nbody\n" + end + "\npublic\n"
	assertPEMNearCuts(t, input, "***\n***\n***\npublic\n",
		len(prefix)+5, len(begin)+len("\nbody\n")+len(prefix)+5)
}

func TestStreamPEMMalformedJSONDoesNotCloseBlock(t *testing.T) {
	t.Parallel()
	const notEnd = `{"note":"-----\u0045ND RSA PRIVATE KEY-----",`
	input := pemBeginRSA + "\n" + notEnd + "\nbody\n" + pemEndRSA + "\npublic\n"
	assertPEMAtSplits(t, input, "***\n***\n***\n***\npublic\n")
}

func TestStreamPEMEndCannotExposeMalformedValue(t *testing.T) {
	t.Parallel()
	end := `{"note":"` + pemEndRSA + " synthetic-unclosed-value"
	assertPEMAtSplits(t, pemBeginRSA+"\n"+end+"\npublic\n", "***\n***\npublic\n")
}

func TestStreamPEMOpenerAtAndPastJSONDepth(t *testing.T) {
	t.Parallel()
	for _, depth := range []int{128, 129} {
		line := strings.Repeat(
			"[",
			depth,
		) + `"-----\u0042EGIN RSA PRIVATE KEY-----"` + strings.Repeat(
			"]",
			depth,
		)
		want := (*Redactor)(nil).Redact(line)
		if depth > 128 {
			want = defaultMask
		}
		assertPEMAtSplits(
			t,
			line+"\nsynthetic-body\n"+pemEndRSA+"\npublic\n",
			want+"\n***\n***\npublic\n",
		)
	}
}

func TestStreamPEMDeepJSONCannotCloseBlock(t *testing.T) {
	t.Parallel()
	const depth = 129
	line := strings.Repeat(
		"[",
		depth,
	) + `"-----\u0045ND RSA PRIVATE KEY-----"` + strings.Repeat(
		"]",
		depth,
	)
	input := pemBeginRSA + "\n" + line + "\nsynthetic-body\n" + pemEndRSA + "\npublic\n"
	assertPEMAtSplits(t, input, "***\n***\n***\n***\npublic\n")
}

func TestStreamPEMMixedJSONTransitions(t *testing.T) {
	t.Parallel()
	const markers = pemEndRSA + ` -----BEGIN EC PRIVATE KEY----- -----\u0045ND EC PRIVATE KEY-----`
	const want = "***\n***\npublic\n"
	assertPEMAtSplits(t, pemBeginRSA+"\n"+`{"note":"`+markers+"\"}\npublic\n", want)
	prefix := pemBeginRSA + "\n" + `{"padding":"` + strings.Repeat("x", 64*1024) + `","note":"`
	assertPEMNearCuts(
		t,
		prefix+markers+"\"}\npublic\n",
		want,
		len(prefix),
		len(prefix)+len(markers)-20,
	)
}

func TestStreamPEMDoesNotUseAnEarlierRawENDOffset(t *testing.T) {
	t.Parallel()
	const begin = `-----BEGIN \u0041 PRIVATE KEY-----`
	const end = `{"note":"-----END \u0041 PRIVATE KEY----- synthetic-body -----END \\u0041 PRIVATE KEY-----"}`
	assertPEMAtSplits(t, begin+"\n"+end+"\npublic\n", "***\n***\npublic\n")
}

func TestStreamPEMDeepConflictingOpenersFailClosed(t *testing.T) {
	t.Parallel()
	const markers = `"-----\u0042EGIN RSA PRIVATE KEY-----","` + labBeginE + `"`
	input := deepPEMLine(
		markers,
	) + "\n-----END EC PRIVATE KEY-----\nsynthetic-body\n" + pemEndRSA + "\n"
	assertPEMAtSplits(t, input, "***\n***\n***\n***\n"+streamPEMOpenTag+"\n")
}

func TestStreamPEMDeepOpenerMustFollowEND(t *testing.T) {
	t.Parallel()
	const begin = `"-----\u0042EGIN EC PRIVATE KEY-----"`
	end := `"` + pemEndRSA + `"`
	input := pemBeginRSA + "\n" + deepPEMLine(begin+","+end) + "\npublic\n"
	assertPEMAtSplits(t, input, "***\n***\npublic\n")
	input = pemBeginRSA + "\n" + deepPEMLine(end+","+begin) + "\nsynthetic-body\n" +
		"-----END EC PRIVATE KEY-----\npublic\n"
	assertPEMAtSplits(t, input, "***\n***\n***\n***\npublic\n")
}

func TestStreamPEMDeepOpenerFollowsLongRawEND(t *testing.T) {
	t.Parallel()
	prefix := `"` + strings.Repeat("x", 64*1024) + `","` + pemEndRSA + `",`
	const begin = `"-----\u0042EGIN EC PRIVATE KEY-----"`
	line := deepPEMLine(prefix + begin)
	head := pemBeginRSA + "\n" + line + "\n"
	input := head + "synthetic-body\n-----END EC PRIVATE KEY-----\npublic\n"
	assertPEMNearCuts(t, input, "***\n***\n***\n***\npublic\n", len(head)-len(begin)-129)
}

func TestStreamPEMAdjacentEscapedOpenerFollowsRawEND(t *testing.T) {
	t.Parallel()
	const markers = `"` + pemEndRSA + `-----\u0042EGIN EC PRIVATE KEY-----"`
	const tail = "\nsynthetic-body\n-----END EC PRIVATE KEY-----\npublic\n"
	const want = "***\n***\n***\n***\npublic\n"
	input := pemBeginRSA + "\n" + deepPEMLine(markers) + tail
	assertPEMAtSplits(t, input, want)
	padding := `"` + strings.Repeat("x", 64*1024) + `",`
	input = pemBeginRSA + "\n" + deepPEMLine(padding+markers) + tail
	assertPEMNearCuts(t, input, want, len(input)-len(tail)-129-len(markers)+len(pemEndRSA))
}

func deepPEMLine(content string) string {
	const depth = 129
	return strings.Repeat("[", depth) + content + strings.Repeat("]", depth)
}

func TestStreamPEMUsesBoundedLabelAcrossLongLines(t *testing.T) {
	t.Parallel()
	label := strings.Repeat("W", 64*1024-len(" PRIVATE KEY")) + " PRIVATE KEY"
	begin, end := "-----BEGIN "+label+"-----", "-----END "+label+"-----"
	input := begin + "\nbody\n" + end + "\npublic\n"
	assertPEMNearCuts(t, input, "***\n***\n***\npublic\n", len(begin), len(input)-len("\npublic\n"))
}

func TestStreamPEMFlushResetsBlockState(t *testing.T) {
	t.Parallel()
	s := openStream(nil)
	if got := s.RedactChunk(
		pemBeginRSA+"\nbody",
	) + s.Flush(); got != "***\n***\n"+streamPEMOpenTag {
		t.Fatalf("first output = %q", got)
	}
	if got := s.Flush() + s.RedactChunk("public\n") + s.Flush(); got != "public\n" {
		t.Fatalf("after Flush = %q", got)
	}
}

func assertPEMAtSplits(t *testing.T, input, want string) {
	t.Helper()
	for cut := range len(input) + 1 {
		assertPEMParts(t, []string{input[:cut], "", input[cut:]}, want)
	}
	assertPEMParts(t, chunksOf(input, 1), want)
}

func assertPEMNearCuts(t *testing.T, input, want string, offsets ...int) {
	t.Helper()
	for _, offset := range offsets {
		for cut := max(0, offset-2); cut <= min(offset+2, len(input)); cut++ {
			assertPEMParts(t, []string{input[:cut], input[cut:]}, want)
		}
	}
	assertPEMParts(t, chunksOf(input, 4093), want)
}

func assertPEMParts(t *testing.T, chunks []string, want string) {
	t.Helper()
	if got := streamOutput(openStream(nil), chunks); got != want {
		t.Fatalf(
			"%d chunks, first %d bytes: got %q, want %q",
			len(chunks),
			len(chunks[0]),
			clip(got),
			want,
		)
	}
}

func FuzzStreamPEMChunking(f *testing.F) {
	f.Add("body", uint16(1))
	f.Add("\r\n\"[\",\r\n"+pemEndRSA+" suffix", uint16(13))
	f.Add(pemBeginRSA+"\n"+pemEndRSA+"\n{\"note\":\n\"value\"}", uint16(2))
	f.Fuzz(func(t *testing.T, body string, width uint16) {
		if len(body) > 4*1024 {
			t.Skip()
		}
		input := pemBeginRSA + "\r\n" + body + "\r\n" + pemEndRSA + "\r\nafter"
		want := streamOutput(openStream(nil), []string{input})
		assertPEMParts(t, chunksOf(input, int(width)%97+1), want)
	})
}
