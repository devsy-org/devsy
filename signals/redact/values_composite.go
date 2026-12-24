package redact

import (
	"encoding/json"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type valueObject struct {
	walk    *valueWalk
	members []valueMember
}

type valueMember struct {
	name    string
	value   any
	natural bool
}

func (w *valueWalk) slogValue(value slog.Value, depth int) any {
	switch value.Kind() {
	case slog.KindGroup:
		return w.slogAttrs(value.Group(), depth)
	case slog.KindTime:
		return w.text(value.Time().Format(time.RFC3339Nano), depth)
	default:
		return w.walk(reflect.ValueOf(value.Any()), depth+1)
	}
}

func (w *valueWalk) slogAttrs(attrs []slog.Attr, depth int) any {
	if !w.collectionFits(len(attrs)) {
		return nil
	}
	object := w.object()
	for _, attr := range attrs {
		object.add(attr.Key, reflect.ValueOf(attr.Value), depth+1, false)
		if w.exhausted() {
			break
		}
	}
	return object.finish()
}

func (w *valueWalk) collectionFits(size int) bool {
	if !w.decodedJSON && size > w.inputLeft/valueNodeCost {
		w.inputLeft = -1
		return false
	}
	w.outputLeft -= 2
	return !w.exhausted()
}

func (w *valueWalk) mapping(v reflect.Value, depth int) any {
	if v.Type().Key().Kind() != reflect.String {
		return w.placeholder(v)
	}
	if v.IsNil() {
		return w.nullValue()
	}
	if !w.collectionFits(v.Len()) || !w.takeMapValues(v) {
		return nil
	}
	object := w.object()
	if w.preflight {
		object.preflightMap(v, depth)
		return nil
	}
	keys := v.MapKeys()
	slices.SortFunc(
		keys,
		func(a, b reflect.Value) int { return strings.Compare(a.String(), b.String()) },
	)
	for _, key := range keys {
		object.add(key.String(), v.MapIndex(key), depth+1, false)
		if w.exhausted() {
			break
		}
	}
	return object.finish()
}

func (o valueObject) preflightMap(v reflect.Value, depth int) {
	iter := v.MapRange()
	for iter.Next() && !o.walk.exhausted() {
		o.add(iter.Key().String(), iter.Value(), depth+1, false)
	}
}

func (w *valueWalk) takeMapValues(v reflect.Value) bool {
	if w.decodedJSON {
		return true
	}
	count := v.Len()
	size := v.Type().Elem().Size()
	if count > 0 && size > uintptr(w.inputLeft/count) {
		w.inputLeft = -1
		return false
	}
	return count == 0 || w.takeText(count*int(size))
}

func (w *valueWalk) structure(v reflect.Value, depth int) any {
	w.outputLeft -= 2
	object := w.object()
	for i := 0; i < v.NumField() && !w.exhausted(); i++ {
		w.inputLeft -= valueNodeCost
		field := v.Type().Field(i)
		if !w.takeText(len(field.Tag)) {
			break
		}
		child := v.Field(i)
		if name, quote, ok := fieldName(field, child); ok {
			object.add(name, child, depth+1, quote)
		}
	}
	return object.finish()
}

func fieldName(field reflect.StructField, value reflect.Value) (string, bool, bool) {
	tag := field.Tag.Get("json")
	if !field.IsExported() || tag == "-" {
		return "", false, false
	}
	name, options, _ := strings.Cut(tag, ",")
	options = "," + options + ","
	if strings.Contains(options, ",omitempty,") && emptyField(value) {
		return "", false, false
	}
	if name == "" {
		name = field.Name
	}
	return name, strings.Contains(options, ",string,"), true
}

func emptyField(value reflect.Value) bool {
	switch value.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return value.Len() == 0
	case reflect.Struct:
		return false
	default:
		return value.IsZero()
	}
}

func (w *valueWalk) object() valueObject {
	return valueObject{walk: w}
}

func (o *valueObject) add(key string, value reflect.Value, depth int, quote bool) {
	w := o.walk
	if !w.takeText(len(key)) {
		return
	}
	if w.preflight {
		w.walk(value, depth)
		return
	}
	name, ok := o.takeName(key)
	if !ok {
		return
	}
	output := w.memberValue(key, value, depth, quote)
	o.members = append(o.members, valueMember{name: name, value: output, natural: name == key})
}

func (w *valueWalk) memberValue(key string, value reflect.Value, depth int, quote bool) any {
	if credentialKey(key) {
		if !w.decodedJSON {
			w.inputLeft -= valueNodeCost
		}
		return w.addString(w.mask())
	}
	before := w.outputLeft
	output := w.walk(value, depth)
	if quote && !w.exhausted() {
		return w.quoteScalar(output, before)
	}
	return output
}

func (o valueObject) takeName(key string) (string, bool) {
	w := o.walk
	name, ok := w.redactor.renderValueText(key, w.outputLeft)
	if !ok {
		w.outputLeft = -1
		return "", false
	}
	w.outputLeft -= jsonStringSize(name) + 1
	if len(o.members) != 0 {
		w.outputLeft--
	}
	return name, !w.exhausted()
}

func (o valueObject) finish() any {
	w := o.walk
	if w.preflight || w.exhausted() {
		return nil
	}
	values := make(map[string]any, len(o.members))
	natural, reserved := o.reservedNames()
	aliases := make(map[string]int)
	for _, member := range o.members {
		name := member.name
		_, used := values[name]
		if used || (!member.natural && natural[name]) {
			var ok bool
			name, ok = w.valueAlias(name, reserved, aliases)
			if !ok {
				return nil
			}
		}
		values[name] = member.value
	}
	return values
}

func (o valueObject) reservedNames() (map[string]bool, map[string]bool) {
	natural := make(map[string]bool, len(o.members))
	reserved := make(map[string]bool, len(o.members))
	for _, member := range o.members {
		reserved[member.name] = true
		if member.natural {
			natural[member.name] = true
		}
	}
	return natural, reserved
}

func (w *valueWalk) valueAlias(
	name string,
	reserved map[string]bool,
	aliases map[string]int,
) (string, bool) {
	alias, ok := unusedKeyWithin(name, reserved, aliases, func(size int) bool {
		return size <= w.outputLeft
	})
	if !ok {
		w.outputLeft = -1
		return "", false
	}
	w.outputLeft -= len(alias) - len(name)
	return alias, true
}

func (w *valueWalk) quoteScalar(value any, before int) any {
	switch value.(type) {
	case string, bool, float32, float64, int64, uint64, json.Number:
		raw, err := json.Marshal(value)
		if err == nil {
			w.outputLeft = before
			return w.renderText(string(raw))
		}
	}
	return value
}

func (w *valueWalk) sequence(v reflect.Value, depth int) any {
	if v.Kind() == reflect.Slice && v.IsNil() {
		return w.nullValue()
	}
	if v.Kind() == reflect.Slice && v.Type().Elem() == reflect.TypeFor[byte]() {
		return w.bytes(v.Bytes(), depth)
	}
	return w.arrayValues(v, depth)
}

func (w *valueWalk) arrayValues(v reflect.Value, depth int) any {
	if !w.collectionFits(v.Len()) {
		return nil
	}
	var out []any
	if !w.preflight {
		out = make([]any, 0, v.Len())
	}
	for i := 0; i < v.Len() && !w.exhausted(); i++ {
		if i > 0 {
			w.outputLeft--
		}
		child := w.walk(v.Index(i), depth+1)
		if !w.preflight {
			out = append(out, child)
		}
	}
	return out
}

func (w *valueWalk) nullValue() any {
	if w.preflight {
		return nil
	}
	return w.number(nil, "null")
}

func (w *valueWalk) bytes(data []byte, depth int) any {
	if depth == 0 && len(data) > maxValueBytes {
		if w.preflight {
			return nil
		}
		return w.redactor.valueMarkerWith(len(data), w.mask)
	}
	if !w.takeText(len(data)) || w.preflight {
		return nil
	}
	return w.redactBytes(data, depth)
}

func (w *valueWalk) redactBytes(data []byte, depth int) any {
	raw := string(data)
	if utf8.ValidString(raw) && validJSONLine(data) {
		return w.structuredBytes(raw, maxValueDepth-depth)
	}
	return w.renderText(raw)
}

func (w *valueWalk) structuredBytes(raw string, limit int) any {
	text, ok := w.redactor.prepareJSONBytes(raw)
	if !ok {
		w.outputLeft = -1
		return nil
	}
	decoded := *w
	// The serialized input has already been charged.
	decoded.decodedJSON = true
	value := decoded.decodeJSONBytes(text)
	if decoded.exhausted() {
		w.outputLeft = decoded.outputLeft
		return nil
	}
	rendered, err := json.Marshal(value)
	if err != nil || len(rendered) != w.outputLeft-decoded.outputLeft {
		w.outputLeft = -1
		return nil
	}
	if w.redactor.unsafeUnescapedJSON(value, string(rendered), w.redactor.ContainsValue) {
		return w.addString(w.mask())
	}
	if !jsonValueDepthFits(string(rendered), limit) {
		return w.addString(string(rendered))
	}
	w.outputLeft = decoded.outputLeft
	return json.RawMessage(rendered)
}

func (r *Redactor) prepareJSONBytes(raw string) (string, bool) {
	if !jsonValueDepthFits(raw, sanitizeJSONDepth) {
		return "", false
	}
	// Repeated masked keys can collapse during decoding.
	s := jsonSanitizer{r: r.normalizedValueMask(), left: sanitizeJSONRendered}
	text := s.maskCompositePEM(raw)
	return text, !s.over()
}

func (w *valueWalk) decodeJSONBytes(text string) any {
	value, ok := w.redactor.decodeSafe(text)
	if !ok {
		return w.addString(w.mask())
	}
	return w.walk(reflect.ValueOf(value), 0)
}

func jsonValueDepthFits(text string, limit int) bool {
	depth := 0
	walkJSONTokens(text, func(start, _ int) bool {
		switch text[start] {
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		}
		return depth <= limit
	})
	return depth <= limit
}
