package redact

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestValueJSONBytesKeepNaturalPEMKeys(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	for _, input := range []string{
		`{"***":"pem-original","a":"-----BEGIN PRIVATE KEY-----","b":"fixture","c":"-----END PRIVATE KEY-----","z":"tail"}`,
		`{"a":"-----BEGIN PRIVATE KEY-----","b":"fixture","c":"-----END PRIVATE KEY-----","***":"pem-original","z":"tail"}`,
	} {
		var out map[string]string
		wire := encodeCompositeValue(t, r.redactValue([]byte(input)))
		if err := json.Unmarshal([]byte(wire), &out); err != nil {
			t.Fatal(err)
		}
		if out["***"] != "pem-original" || out["z"] != "tail" {
			t.Errorf("natural members changed: %q, %q", out["***"], out["z"])
		}
	}
}

func TestValueJSONBytesPriceScopedPEMAliases(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	input := []byte(`[` +
		`{"\u002a**":"kept","***_1":"suffix","a":"-----BEGIN PRIVATE KEY-----",` +
		`"b":"-----END PRIVATE KEY-----"},` +
		`{"a":"-----BEGIN PRIVATE KEY-----","b":"-----END PRIVATE KEY-----"}]`)
	const want = `[{"***":"kept","***_1":"suffix","***_2":"***","a":"***"},{"***":"***","a":"***"}]`
	walk := valueWalk{redactor: r, inputLeft: maxValueBytes, outputLeft: maxValueBytes}
	walk.walk(reflect.ValueOf(input), 0)
	wire := encodeCompositeValue(t, r.redactValue(input))
	if wire != want || maxValueBytes-walk.outputLeft != len(wire) {
		t.Errorf(
			"scoped aliases or their price differ: %s, priced %d",
			wire,
			maxValueBytes-walk.outputLeft,
		)
	}
}
