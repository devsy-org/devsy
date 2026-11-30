package diagnosticredact

import (
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/logging/redact"
	"github.com/stretchr/testify/assert"
)

func TestRecordsHandleManyBlankRecordsInLinearTime(t *testing.T) {
	input := strings.Repeat("\n", 100_000) + "tail"
	start := time.Now()
	output := Records(redact.FromEntries(nil), input)
	assert.Equal(t, input, output)
	assert.Less(t, time.Since(start), time.Second)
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
