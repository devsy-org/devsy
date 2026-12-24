package redact

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

const (
	compositeDetailKey = "detail"
	compositeLabelKey  = "label"
	compositeFixture   = "<composite-fixture>"
	compositeEscaped   = `\u003ccomposite-fixture\u003e`
)

func TestRedactCompositeWalksKnownValues(t *testing.T) {
	t.Parallel()
	type record struct {
		Public string `json:"note"`
		Hidden string `json:"-"`
		Count  int    `json:"count,string"`
		Secret string `json:"password"`
		Empty  string `json:"empty,omitempty"`
	}
	input := map[string]any{
		"items": []any{
			record{Public: "kept", Hidden: valueFixture, Count: 42, Secret: valueFixture},
		},
		"group": slog.Group(compositeDetailKey, slog.Any(compositeLabelKey, "kept")),
	}
	const want = `{"group":{"detail":{"label":"kept"}},"items":[{"count":"42","note":"kept","password":"***"}]}`
	if got := encodeCompositeValue(t, valueRedactor().redactValue(input)); got != want {
		t.Errorf("composite = %s, want %s", got, want)
	}
}

func TestRedactCompositeByteInputBoundary(t *testing.T) {
	t.Parallel()
	const capBytes = 65536
	r := valueRedactor()
	for _, size := range []int{capBytes - 1, capBytes, capBytes + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			t.Parallel()
			input := []byte(`"` + strings.Repeat("x", size-2) + `"`)
			got := r.redactValue(input)
			if size <= capBytes {
				if rendered := encodeCompositeValue(t, got); rendered != string(input) {
					t.Errorf("got %T with %d encoded bytes, want the full JSON", got, len(rendered))
				}
				return
			}
			if got != valueOverflow("[truncated 65537 bytes]") {
				t.Errorf("oversized byte input must return a typed marker alone, got %T", got)
			}
		})
	}
}

func TestRedactCompositeNestedInputBoundary(t *testing.T) {
	t.Parallel()
	r := valueRedactor()
	for _, size := range []int{65535, 65536, 65537} {
		input := []string{strings.Repeat("x", size-128)}
		got := r.redactValue(input)
		if size > 65536 {
			if _, overflow := got.(valueOverflow); !overflow {
				t.Errorf("input cost %d: expected typed overflow, got %T", size, got)
			}
			continue
		}
		if rendered := encodeCompositeValue(t, got); len(rendered) != len(input[0])+4 {
			t.Errorf("input cost %d: got %d encoded bytes", size, len(rendered))
		}
	}
}

func TestRedactCompositeEncodedOutputBoundary(t *testing.T) {
	t.Parallel()
	const capBytes = 65536
	r := valueRedactor()
	for _, size := range []int{capBytes - 1, capBytes, capBytes + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			t.Parallel()
			escaped := strings.Repeat("<", (size-4)/6)
			input := []string{escaped + strings.Repeat("x", (size-4)%6)}
			got := r.redactValue(input)
			if size <= capBytes {
				if rendered := encodeCompositeValue(t, got); len(rendered) != size {
					t.Errorf("got %T with %d encoded bytes, want %d", got, len(rendered), size)
				}
				return
			}
			if _, ok := got.(valueOverflow); !ok {
				t.Errorf("expected typed output overflow, got %T", got)
			}
		})
	}
}

func TestRedactCompositeUsesSharedRegistryGuard(t *testing.T) {
	t.Parallel()
	for _, check := range []struct {
		name       string
		registered string
		mask       string
		want       any
	}{
		{"raw child", compositeFixture, compositeEscaped, defaultMask},
		{"encoded object", `{"password":"***"}`, defaultMask, defaultMask},
		{"both masks unsafe", `"`, compositeEscaped, valueOmitted{}},
	} {
		t.Run(check.name, func(t *testing.T) {
			t.Parallel()
			r := New(Options{Mask: check.mask, Values: []string{check.registered}})
			if got := r.redactValue(map[string]any{keyPassword: "example"}); got != check.want {
				t.Errorf("shared guard result = %T, want %T", got, check.want)
			}
		})
	}
}

func TestRedactCompositeByteJSONRespectsRemainingDepth(t *testing.T) {
	t.Parallel()
	r := valueRedactor()
	for _, layers := range []int{30, 31, 32} {
		raw := strings.Repeat("[", layers) + "0" + strings.Repeat("]", layers)
		got, _ := r.redactValue([]any{[]byte(raw)}).([]any)
		if len(got) != 1 {
			t.Fatalf("layers %d: expected one element, got %T", layers, got)
		}
		_, structured := got[0].(json.RawMessage)
		if structured != (layers <= 31) {
			t.Errorf("layers %d: expected structured = %t, got %T", layers, layers <= 31, got[0])
		}
	}
}

func TestRedactCompositeChecksRawJSONStrings(t *testing.T) {
	t.Parallel()
	r := New(Options{Mask: compositeEscaped, Values: []string{compositeFixture}})
	input := []byte(`{"password":"example","note":"kept"}`)
	if got := r.redactValue(input); got != defaultMask {
		t.Errorf("expected a safe replacement for the registered JSON string, got %T", got)
	}
}

type compositePanicScalar int

func (compositePanicScalar) MarshalJSON() ([]byte, error) {
	panic("caller marshaler called")
}

func TestRedactCompositeRetainsSharedValuesAndCutsCycles(t *testing.T) {
	t.Parallel()
	loop := map[string]any{"count": compositePanicScalar(42)}
	loop["loop"] = loop
	shared := []any{"kept"}
	got := encodeCompositeValue(t, valueRedactor().redactValue([]any{loop, shared, shared}))
	const want = `[{"count":42,"loop":"[redacted map[string]interface {}]"},["kept"],["kept"]]`
	if got != want {
		t.Errorf("cycle or shared value changed: got %s, want %s", got, want)
	}
}

func TestRedactCompositeKeyCollisionsAreStable(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{"fixtureA", "fixtureB"}})
	input := map[string]string{"fixtureB": "second", "fixtureA": "first", "***_1": "existing"}
	const want = `{"***":"first","***_1":"existing","***_2":"second"}`
	for range 20 {
		if got := encodeCompositeValue(t, r.redactValue(input)); got != want {
			t.Fatalf("redacted aliases changed: got %s, want %s", got, want)
		}
	}
}

func FuzzRedactComposite(f *testing.F) {
	for _, seed := range []string{"", "context", "bad bytes \xff", `{"note":"kept"}`} {
		f.Add(seed)
	}
	r := valueRedactor()
	f.Fuzz(func(t *testing.T, public string) {
		input := map[string]any{
			"composite_message": []any{public + " " + valueFixture, []byte(public)},
			keyPassword:         valueFixture,
		}
		rendered := encodeCompositeValue(t, r.redactValue(input))
		if len(rendered) > maxValueBytes || strings.Contains(rendered, valueFixture) {
			t.Fatal("composite output exceeded its budget or matched a registered fixture")
		}
	})
}

func BenchmarkRedactCompositeOversized(b *testing.B) {
	r := valueRedactor()
	for _, size := range []int{1 << 20, 16 << 20} {
		b.Run(fmt.Sprintf("%dMiB", size>>20), func(b *testing.B) {
			dense := strings.Repeat("password=sample ", 1024)
			input := []any{dense, []byte(strings.Repeat("x", size))}
			b.ReportAllocs()
			for b.Loop() {
				_ = r.redactValue(input)
			}
		})
	}
}

func encodeCompositeValue(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}
