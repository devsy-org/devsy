package diagnosticredact

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/logging/redact"
	"github.com/stretchr/testify/assert"
)

// bestRecordsTime returns the fastest of several runs, so a slow or busy
// machine inflates both sizes alike instead of failing a fixed deadline.
func bestRecordsTime(t *testing.T, lines int) time.Duration {
	t.Helper()
	redactor := redact.FromEntries(nil)
	input := strings.Repeat("\n", lines) + "tail"
	best := time.Duration(1 << 62)
	for range 7 {
		start := time.Now()
		output := Records(redactor, input)
		best = min(best, time.Since(start))
		assert.Equal(t, input, output)
	}
	return best
}

func TestRecordsHandleManyBlankRecordsInLinearTime(t *testing.T) {
	const small, large = 12_500, 200_000
	// 16 times the input costs about 16 times as long when linear and about
	// 256 times as long when quadratic; 100 sits between them with room for noise.
	ratio := float64(bestRecordsTime(t, large)) / float64(bestRecordsTime(t, small))
	assert.Less(t, ratio, 100.0, "16x the blank records took %.1fx as long", ratio)
}

func TestRecordsKeepPlainBracketedTextUnmasked(t *testing.T) {
	redactor := redact.FromEntries(nil)
	for _, input := range []string{
		"[1, 2 workers] ready\npublic tail",
		"[INFO] ready\n[1, 2 workers] ready\npublic tail",
		"{not json} ready\npublic tail",
	} {
		assert.Equal(t, input, Records(redactor, input), input)
	}
}

func TestRecordsMaskUnterminatedJSONRecordThroughItsEnd(t *testing.T) {
	const canary = "synthetic-unterminated-canary"
	redactor := redact.FromEntries(nil)
	input := "public head\n{\n  \"Cookie\": \"" + canary + "\"\n"
	output := Records(redactor, input)
	assert.NotContains(t, output, canary)
	assert.Contains(t, output, "public head\n")
}

func TestRecordsMaskOversizedStructuredRecordsWithoutExposingTheirTail(t *testing.T) {
	const canary = "synthetic-oversized-cookie"
	redactor := redact.FromEntries(nil)
	head := "{\"details\":[\"" + strings.Repeat("x", maxStructuredRecordBytes) + `\"}]","next"],`
	input := "public head\n" + head + "\n" + `"Cookie":"` + canary + `"`
	assert.Equal(t, "public head\n"+redactor.Mask(), Records(redactor, input))
	assert.Equal(t, "public head\n"+redactor.Mask()+"\r\npublic tail",
		Records(redactor, input+"}\r\npublic tail"))
}

func TestRecordsMaskStructuredArraysThatStartWithScalars(t *testing.T) {
	redactor := redact.FromEntries(nil)
	const canary = "synthetic-array-cookie"
	input := "public head\n[1,\n{\"Cookie\":\"" + canary + "\"}]\npublic tail"
	output := Records(redactor, input)
	assert.NotContains(t, output, canary)
	assert.Contains(t, output, "public head\n[1,")
	assert.Contains(t, output, "\"Cookie\":\"***\"")
	assert.Contains(t, output, "]\npublic tail")
}

func TestRecordsMaskObjectsThatStopDecodingAfterRegisteredNumbersAreMasked(t *testing.T) {
	const canary = "synthetic-registered-number-cookie"
	redactor := redact.New(redact.Options{Values: []string{"123456789012"}})
	object := "{\"id\": 123456789012,\n  \"Cookie\": \"" + canary + "\"\n}"
	for _, input := range []string{object, object + "\npublic tail"} {
		for _, mask := range []func(*redact.Redactor, string) string{Records, Record} {
			output := mask(redactor, input)
			assert.NotContains(t, output, canary)
			assert.NotContains(t, output, "123456789012")
			assert.Equal(t,
				strings.HasSuffix(input, "public tail"),
				strings.HasSuffix(output, "\npublic tail"))
		}
	}
}

func TestRecordsMaskUnclosedObjectsAfterRegisteredNumbersAreMasked(t *testing.T) {
	const canary = "synthetic-unclosed-number-cookie"
	redactor := redact.New(redact.Options{Values: []string{"123456789012"}})
	deep := strings.Repeat("[", maxStructuredRecordDepth+10)
	for _, input := range []string{
		"{\"id\": 123456789012,\n  \"Cookie\": \"" + canary + "\"\n",
		"{\"id\": 123456789012, \"a\": [}\n  \"Cookie\": \"" + canary + "\"\n",
		"{\"id\": 123456789012, \"a\": " + deep + "\n  \"Cookie\": \"" + canary + "\"\n",
	} {
		for _, mask := range []func(*redact.Redactor, string) string{Records, Record} {
			output := mask(redactor, input)
			assert.NotContains(t, output, canary)
			assert.NotContains(t, output, "123456789012")
		}
	}
}

func TestRecordsMaskListsWhoseFirstElementIsARegisteredValue(t *testing.T) {
	const canary = "synthetic-list-member-canary"
	redactor := redact.New(redact.Options{Values: []string{"123456789012"}})
	for _, body := range []string{
		",\n\"Cookie\": \"" + canary + "\"\n]",
		",\n\"password\": \"" + canary + "\"\n]",
		",\n\"" + canary + "\"\n]",
		"\n\"Cookie\": \"" + canary + "\"\n]",
		",\nAuthorization: Bearer " + canary + "\n]",
		",\n{\n\"Cookie\": \"" + canary + "\"\n}\n]",
	} {
		for _, mask := range []func(*redact.Redactor, string) string{Records, Record} {
			output := mask(redactor, "[123456789012"+body+"\npublic tail")
			assert.NotContains(t, output, canary, body)
			assert.True(t, strings.HasSuffix(output, "\npublic tail"), body)
			unclosed := "[123456789012" + strings.TrimSuffix(body, "\n]")
			assert.NotContains(t, mask(redactor, unclosed), canary, body)
		}
	}
}

func cartesian(sets ...[]string) [][]string {
	product := [][]string{nil}
	for _, set := range sets {
		var next [][]string
		for _, prefix := range product {
			for _, value := range set {
				next = append(next, append(slices.Clone(prefix), value))
			}
		}
		product = next
	}
	return product
}

func TestRecordsMaskContainersWhoseFirstElementIsARegisteredValue(t *testing.T) {
	const canary = "synthetic-container-member-canary"
	redactor := redact.New(redact.Options{Values: []string{"123456789012"}})
	bodies := []string{
		"\"Cookie\": \"" + canary + "\"",
		"\"password\": \"" + canary + "\"",
		"\"" + canary + "\"",
		"Authorization: Bearer " + canary,
		"{\"Cookie\": \"" + canary + "\"}",
	}
	for _, fields := range cartesian(
		[]string{"", "public head\n"},
		[]string{"", "  ", "\t"},
		[]string{"\n", "\r\n"},
		[]string{"[", "{"},
		[]string{"123456789012", "123456789012345", "9123456789012", "12***", "1234567890123.5"},
		[]string{",", ""},
		bodies,
		[]string{"", "]", "}"},
	) {
		head, indent, eol, opener, first, sep, body, closer := fields[0], fields[1], fields[2],
			fields[3], fields[4], fields[5], fields[6], fields[7]
		input := head + indent + opener + first + sep + eol + indent + "  " + body + closer
		for _, mask := range []func(*redact.Redactor, string) string{Records, Record} {
			assert.NotContains(t, mask(redactor, input), canary, input)
		}
	}
}

func TestRecordsKeepPublicTailsAfterClosedContainersWithRegisteredFirstElements(t *testing.T) {
	const canary = "synthetic-closed-container-canary"
	redactor := redact.New(redact.Options{Values: []string{"123456789012"}})
	for _, eol := range []string{"\n", "\r\n"} {
		for _, pair := range [][2]string{{"[", "]"}, {"{", "}"}} {
			input := pair[0] + "123456789012," + eol + "  \"Cookie\": \"" + canary + "\"" +
				eol + pair[1] + eol + "public tail"
			for _, mask := range []func(*redact.Redactor, string) string{Records, Record} {
				output := mask(redactor, input)
				assert.NotContains(t, output, canary, input)
				assert.True(t, strings.HasSuffix(output, "public tail"), input)
			}
		}
	}
}

func TestRecordsKeepBracketedProseThatStartsWithARegisteredValue(t *testing.T) {
	redactor := redact.New(redact.Options{Values: []string{"123456789012"}})
	for _, input := range []string{
		"[123456789012 workers] ready\npublic tail",
		"[123456789012 starting up\npublic tail",
		"{123456789012 workers} ready\r\npublic tail",
		"{123456789012 starting up\npublic tail",
		"[123456789012345 starting up\npublic tail",
		"{9123456789012 starting up\r\npublic tail",
		"  [123456789012 starting up\r\npublic tail",
	} {
		for _, mask := range []func(*redact.Redactor, string) string{Records, Record} {
			output := mask(redactor, input)
			assert.NotContains(t, output, "123456789012", input)
			assert.True(t, strings.HasSuffix(output, "public tail"), input)
		}
	}
}

func TestRecordsHideTheRestAfterAnUnclosedMaskLedOpenerWithADelimiter(t *testing.T) {
	redactor := redact.New(redact.Options{Values: []string{"123456789012"}})
	for _, input := range []string{
		"line1\n[123456789012: starting\nline3",
		"line1\n{123456789012,\r\nline3",
		"line1\n[9123456789012\nline3",
	} {
		for _, mask := range []func(*redact.Redactor, string) string{Records, Record} {
			output := mask(redactor, input)
			assert.True(t, strings.HasPrefix(output, "line1\n"), input)
			assert.NotContains(t, output, "line3", input)
		}
	}
}

func TestRecordsStayLinearOnRepeatedMaskLedOpeners(t *testing.T) {
	redactor := redact.New(redact.Options{Values: []string{"123456789012"}})
	for _, line := range []string{"[123456789012,\n", "{123456789012,\r\n", "{\"a\": 123456789012,\n"} {
		input := strings.Repeat(line, 100_000) + "public tail"
		start := time.Now()
		output := Records(redactor, input)
		assert.Less(t, time.Since(start), 5*time.Second, line)
		assert.NotContains(t, output, "123456789012", line)
	}
}

func TestRecordsStayLinearOnRepeatedMalformedOpeners(t *testing.T) {
	redactor := redact.FromEntries(nil)
	input := strings.Repeat("{\"a\": x\n", 200_000) + "public tail"
	start := time.Now()
	output := Records(redactor, input)
	assert.Less(t, time.Since(start), 5*time.Second)
	assert.NotContains(t, output, "\"a\"")
	assert.NotContains(t, output, "public tail")
}

func TestRecordsKeepPublicTailsAfterManyShortMalformedObjects(t *testing.T) {
	redactor := redact.FromEntries(nil)
	input := strings.Repeat("{\"msg\": oops}\n", 2_000) + "public tail"
	assert.True(t, strings.HasSuffix(Records(redactor, input), "public tail"))
}

func TestRecordsKeepMalformedOpenersWithoutAClosingBracketThroughTheLine(t *testing.T) {
	redactor := redact.FromEntries(nil)
	output := Records(redactor, "{\"a\": x}}\npublic tail}")
	assert.Contains(t, output, "\npublic tail}")
}

func TestRecordsMaskMalformedJSONOnlyThroughTheLine(t *testing.T) {
	const canary = "synthetic-malformed-canary"
	redactor := redact.FromEntries(nil)
	output := Records(redactor, "{\"a\": "+canary+"\npublic tail")
	assert.NotContains(t, output, canary)
	assert.Contains(t, output, "\npublic tail")
}
