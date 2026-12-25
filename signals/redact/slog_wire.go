package redact

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type slogFormat uint8

const (
	slogCustom slogFormat = iota
	slogJSON
	slogText
	slogRenderScratch = 6 * (maxValueBytes + 1)
)

type slogWire struct {
	out    bytes.Buffer
	format func(slog.Record)
	mode   slogFormat
	mask   slogMask
}

func newSlogWire(ctx context.Context, mode slogFormat) *slogWire {
	wire := &slogWire{mode: mode}
	var sink slog.Handler
	switch mode {
	case slogJSON:
		sink = slog.NewJSONHandler(&wire.out, nil)
	case slogText:
		sink = slog.NewTextHandler(&wire.out, nil)
	default:
		return wire
	}
	wire.format = func(record slog.Record) {
		_ = sink.Handle(ctx, record)
	}
	return wire
}

// Format only values already copied to trusted, bounded types.
func (w *slogWire) encode(value slog.Value) string {
	if cached := w.mask.encoded(value); cached != "" {
		return cached
	}
	if w.format == nil {
		data, _ := json.Marshal(value.Any())
		return string(data)
	}
	w.out.Reset()
	record := slog.NewRecord(time.Time{}, slog.LevelInfo, "", 0)
	const probeKey = "x"
	record.AddAttrs(slog.Attr{Key: probeKey, Value: value})
	w.format(record)
	raw := w.out.String()
	if w.mode == slogText {
		return slogWireField(raw, `level=INFO msg="" x=`, "\n")
	}
	return slogWireField(raw, `{"level":"INFO","msg":"","x":`, "}\n")
}

func slogWireField(raw, prefix, suffix string) string {
	field, hasPrefix := strings.CutPrefix(raw, prefix)
	field, hasSuffix := strings.CutSuffix(field, suffix)
	if !hasPrefix || !hasSuffix {
		return ""
	}
	return field
}

func (w *attrWalk) safeWire(value slog.Value) bool {
	return w.safeWireEncoding(w.wire.encode(value))
}

func (w *attrWalk) safeWireEncoding(encoded string) bool {
	return len(encoded) != 0 && len(encoded) <= maxValueBytes && !w.redactor.ContainsValue(encoded)
}

func (w *attrWalk) configuredSlogMask() string {
	return w.wire.mask.value
}

type slogMask struct {
	value, plain, overflow string
	jsonCost               int
}

func (m slogMask) encoded(value slog.Value) string {
	if m.plain == "" {
		return ""
	}
	if value.Kind() == slog.KindString && value.String() == m.value {
		return m.plain
	}
	if value.Kind() == slog.KindAny {
		if raw, ok := value.Any().(valueOverflow); ok && string(raw) == m.value {
			return m.overflow
		}
	}
	return ""
}

func newSlogMask(r *Redactor, mode slogFormat) slogMask {
	if mode == slogCustom {
		return slogMask{value: r.valueMask()}
	}
	mask := r.Mask()
	if mask == defaultMask {
		return slogMask{value: mask}
	}
	if result := priceSlogMask(r, mode, boundedSlogMask(mask)); result.value != "" {
		return result
	}
	return slogMask{value: defaultMask}
}

func boundedSlogMask(mask string) string {
	if len(mask) <= maxValueBytes {
		return strings.ToValidUTF8(mask, utf8Replacement)
	}
	var out strings.Builder
	invalid := false
	for len(mask) != 0 {
		_, size := utf8.DecodeRuneInString(mask)
		if size == 1 && mask[0] >= utf8.RuneSelf {
			if !invalid {
				out.WriteString(utf8Replacement)
			}
			invalid = true
		} else {
			out.WriteString(mask[:size])
			invalid = false
		}
		mask = mask[size:]
		if out.Len() > maxValueBytes {
			return ""
		}
	}
	return out.String()
}

func priceSlogMask(r *Redactor, mode slogFormat, mask string) slogMask {
	if mask == "" || len(mask) > maxValueBytes || r.ContainsValue(mask) {
		return slogMask{}
	}
	wire := newSlogWire(context.Background(), mode)
	plain := wire.encode(slog.StringValue(mask))
	if len(plain) == 0 || len(plain) > maxValueBytes || r.ContainsValue(plain) {
		return slogMask{}
	}
	overflow := wire.encode(slog.AnyValue(valueOverflow(mask)))
	return slogMask{value: mask, plain: plain, overflow: overflow, jsonCost: jsonStringLen(mask)}
}

func (w *attrWalk) slogText(text string) any {
	if w.wire.mode == slogCustom {
		return w.redactor.redactBounded(text)
	}
	if len(text) <= maxValueBytes {
		if out, ok := w.redactor.redactValueTextWithMask(
			text,
			slogRenderScratch,
			w.configuredSlogMask,
			w.wire.mask.jsonCost,
		); ok &&
			len(out) <= maxValueBytes {
			if len(w.wire.encode(slog.StringValue(out))) <= maxValueBytes {
				return out
			}
		}
	}
	return w.redactor.valueMarkerWith(len(text), w.configuredSlogMask)
}

func (w *attrWalk) guardValue(value any) (slog.Value, bool) {
	if safe, ok := w.checkedSlogValue(value); ok {
		return safe, true
	}
	return w.maskValue(value)
}

func (w *attrWalk) checkedSlogValue(value any) (slog.Value, bool) {
	safe, ok := safeSlogValue(value)
	if !ok || w.unsafeSlogValue(value) {
		return slog.Value{}, false
	}
	return safe, w.safeWire(safe)
}

func (w *attrWalk) unsafeSlogValue(value any) bool {
	if w.redactor == nil || w.redactor.matcher == nil {
		return false
	}
	if _, scalar := slogName(value); scalar && w.wire.mode != slogCustom {
		return w.redactor.matchesRawValue(value)
	}
	return w.redactor.unsafeValue(value)
}

func (w *attrWalk) maskValue(value any) (slog.Value, bool) {
	for _, mask := range [...]string{w.configuredSlogMask(), defaultMask} {
		if safe, ok := w.checkedSlogMask(mask, value); ok {
			return safe, true
		}
	}
	return slog.Value{}, false
}

func (w *attrWalk) checkedSlogMask(mask string, cause any) (slog.Value, bool) {
	if _, overflow := cause.(valueOverflow); overflow {
		return w.checkedSlogValue(valueOverflow(mask))
	}
	return w.checkedSlogValue(mask)
}

func (w *attrWalk) message(text string) (string, bool) {
	result := w.slogText(text)
	for _, choice := range [...]any{result, w.configuredSlogMask(), defaultMask, ""} {
		msg, ok := slogName(choice)
		if ok && w.safeSlogMessage(msg) {
			return msg, true
		}
	}
	return "", false
}

func (w *attrWalk) safeSlogMessage(msg string) bool {
	if w.redactor.ContainsValue(msg) {
		return false
	}
	encoded := w.wire.encode(slog.StringValue(msg))
	if !w.safeWireEncoding(encoded) {
		return false
	}
	switch w.wire.mode {
	case slogJSON:
		return !w.redactor.ContainsValue(`"msg":` + encoded)
	case slogText:
		return !w.redactor.ContainsValue(`msg=` + encoded)
	default:
		return true
	}
}

func (w *attrWalk) safeName(name string) bool {
	return len(name) <= maxValueBytes && !w.redactor.ContainsValue(name) &&
		w.safeWire(slog.StringValue(name))
}

func (w *attrWalk) appendPath(path, name string) (string, bool) {
	if w.wire.mode != slogText {
		return path, true
	}
	full, ok := textSlogPath(path, name)
	if !ok {
		return "", false
	}
	key := w.textMemberName(path, full, name)
	return full, len(key) != 0 && len(key) <= maxValueBytes &&
		!w.redactor.ContainsValue(full) && !w.redactor.ContainsValue(key)
}

func (w *attrWalk) textMemberName(parent, path, originalLeaf string) string {
	if parent != "" && originalLeaf == "" {
		return strconv.Quote(path)
	}
	return w.wire.encode(slog.StringValue(path))
}

func (w *attrWalk) unsafeSlogTextMember(attr slog.Attr, parent, path string) bool {
	encoded := w.wire.encode(attr.Value)
	key := w.textMemberName(parent, path, attr.Key)
	text, _ := slogName(attr.Value.Any())
	return w.redactor.ContainsValue(key+"="+encoded) || w.redactor.ContainsValue(path+"="+text)
}

func textSlogPath(path, name string) (string, bool) {
	if path == "" {
		return name, true
	}
	if len(path)+1+len(name) > maxValueBytes {
		return "", false
	}
	return path + "." + name, true
}
