package redact

import (
	"encoding/json"
	"log/slog"
	"math"
	"reflect"
	"strconv"
	"strings"
)

const (
	maxValueBytes    = 64 << 10
	maxValueDepth    = 32
	valueNodeCost    = 128
	maxValueTypeName = 1024
	utf8Replacement  = "\uFFFD"
)

type valueWalk struct {
	redactor              *Redactor
	active                [maxValueDepth]valueIdentity
	inputLeft, outputLeft int
	preflight             bool
	decodedJSON           bool
	stockSlogMask         valueTextMask
}

type valueIdentity struct {
	typ     reflect.Type
	pointer uintptr
	length  int
}

type valueOverflow string

type valueOmitted struct{}

type valueTextMask struct {
	value    string
	jsonCost int
}

// redactValue copies known values into JSON-safe types without invoking their
// rendering methods. Unsupported values, cycles and deep nesting are replaced
// with type placeholders. Oversized values are truncated.
func (r *Redactor) redactValue(v any) any {
	return r.guardComposite(r.walkValue(v, maxValueBytes, valueTextMask{}))
}

func (r *Redactor) walkValue(v any, scratch int, stockSlogMask valueTextMask) any {
	w := valueWalk{
		redactor:      r,
		inputLeft:     maxValueBytes,
		outputLeft:    scratch,
		stockSlogMask: stockSlogMask,
	}
	result := w.checked(reflect.ValueOf(v), 0)
	if w.exhausted() {
		return r.valueMarkerWith(maxValueBytes, w.mask)
	}
	return result
}

// Check the input budget before scanning any text. An early, dense field
// must not use the scanner's scratch space if a later field is oversized.
func (w *valueWalk) checked(v reflect.Value, depth int) any {
	check := *w
	check.preflight = true
	check.walk(v, depth)
	if check.exhausted() {
		w.inputLeft = -1
		return nil
	}
	return w.walk(v, depth)
}

func (w *valueWalk) exhausted() bool {
	return w.inputLeft < 0 || w.outputLeft < 0
}

func (w *valueWalk) walk(v reflect.Value, depth int) any {
	if depth > 0 && !w.decodedJSON {
		w.inputLeft -= valueNodeCost
	}
	if w.exhausted() {
		return nil
	}
	if v.Kind() == reflect.Interface {
		v = v.Elem()
	}
	if !v.IsValid() {
		if w.preflight {
			return nil
		}
		return w.number(nil, "null")
	}
	if !w.allowsValue(v, depth) {
		return w.placeholder(v)
	}
	return w.walkKnown(v, depth)
}

func (w *valueWalk) allowsValue(v reflect.Value, depth int) bool {
	return w.decodedJSON || (depth < maxValueDepth && w.enter(v, depth))
}

func (w *valueWalk) walkKnown(v reflect.Value, depth int) any {
	typ := v.Type()
	switch {
	case typ.Implements(reflect.TypeFor[error]()):
		return w.placeholder(v)
	case typ == reflect.TypeFor[slog.Value]():
		value, _ := reflect.TypeAssert[slog.Value](v)
		return w.slogValue(value, depth)
	case typ == reflect.TypeFor[slog.Attr]():
		attr, _ := reflect.TypeAssert[slog.Attr](v)
		return w.slogAttrs([]slog.Attr{attr}, depth)
	case typ == reflect.TypeFor[json.Number]():
		return w.jsonNumber(v.String())
	default:
		return w.walkKind(v, depth)
	}
}

func (w *valueWalk) walkKind(v reflect.Value, depth int) any {
	switch v.Kind() {
	case reflect.String:
		return w.text(v.String(), depth)
	case reflect.Pointer:
		return w.walk(v.Elem(), depth+1)
	case reflect.Map:
		return w.mapping(v, depth)
	case reflect.Struct:
		return w.structure(v, depth)
	case reflect.Array, reflect.Slice:
		return w.sequence(v, depth)
	default:
		return w.scalar(v)
	}
}

func (w *valueWalk) enter(v reflect.Value, depth int) bool {
	switch v.Kind() {
	case reflect.Map, reflect.Pointer, reflect.Slice:
		id := valueIdentity{typ: v.Type(), pointer: v.Pointer()}
		if v.Kind() == reflect.Slice {
			id.length = v.Len()
		}
		for _, parent := range w.active[:depth] {
			if id.pointer != 0 && parent == id {
				return false
			}
		}
		w.active[depth] = id
	default:
		w.active[depth] = valueIdentity{}
	}
	return true
}

func (w *valueWalk) placeholder(v reflect.Value) any {
	if w.preflight {
		return nil
	}
	label := "[redacted "
	if v.Type().Implements(reflect.TypeFor[error]()) {
		label = "[error "
	}
	text := v.Type().String()
	if len(text) > maxValueTypeName {
		text = v.Kind().String()
	}
	return w.text(label+text+"]", 1)
}

func (w *valueWalk) scalar(v reflect.Value) any {
	if w.preflight {
		return nil
	}
	switch v.Kind() {
	case reflect.Bool:
		return w.number(v.Bool(), strconv.FormatBool(v.Bool()))
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return w.number(v.Int(), strconv.FormatInt(v.Int(), 10))
	case reflect.Uint, reflect.Uint8, reflect.Uint16,
		reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return w.number(v.Uint(), strconv.FormatUint(v.Uint(), 10))
	case reflect.Float32, reflect.Float64:
		return w.float(v)
	default:
		return w.placeholder(v)
	}
}

func (w *valueWalk) float(v reflect.Value) any {
	number := v.Float()
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return w.placeholder(v)
	}
	var value any = number
	if v.Kind() == reflect.Float32 {
		value = float32(number)
	}
	if w.redactor.ContainsValue(strconv.FormatFloat(number, 'g', -1, v.Type().Bits())) {
		return w.addString(w.mask())
	}
	raw, _ := json.Marshal(value)
	return w.number(value, string(raw))
}

func (w *valueWalk) jsonNumber(value string) any {
	if !w.takeText(len(value)) || w.preflight {
		return nil
	}
	if !w.decodedJSON && !validJSONNumber(value) {
		return w.renderText(value)
	}
	return w.number(json.Number(value), value)
}

func validJSONNumber(value string) bool {
	return value != "" && strings.ContainsRune("-0123456789", rune(value[0])) &&
		strings.TrimSpace(value) == value && isUnquotedJSONScalar(value)
}

func (w *valueWalk) number(value any, text string) any {
	if w.redactor.ContainsValue(text) {
		return w.addString(w.mask())
	}
	w.outputLeft -= len(text)
	return value
}
