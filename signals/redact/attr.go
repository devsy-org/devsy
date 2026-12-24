package redact

import (
	"log/slog"
)

const (
	maxAttrNodes  = 1 << 14
	maxAliasTries = 4 * (maxAttrNodes + 1)
	maxGroupDepth = maxValueDepth
	exhaustedKey  = "redacted"
)

type attrWalk struct {
	redactor  *Redactor
	wire      *slogWire
	left      int
	aliasLeft int
	marked    bool
}

func (w *attrWalk) exhausted() slogMember {
	w.marked = true
	member := w.exhaustedName()
	value, valueOK := w.maskValue(nil)
	if !member.present || !valueOK {
		return slogMember{}
	}
	member.value = value
	return member
}

func (w *attrWalk) exhaustedName() slogMember {
	key, ok := w.redactAttrName(exhaustedKey, true)
	return slogMember{name: key, generated: true, present: ok}
}

func (w *attrWalk) visit() bool {
	w.left--
	return w.left >= 0
}

func (w *attrWalk) redactAttrName(name string, whole bool) (string, bool) {
	if !whole || len(name) > maxValueBytes || !w.redactor.ContainsValue(name) {
		safe, ok := slogName(w.redactor.guardComposite(w.slogText(name)))
		if ok && w.safeName(safe) {
			return safe, true
		}
	}
	for _, mask := range [...]string{w.configuredSlogMask(), defaultMask} {
		if w.safeName(mask) {
			return mask, true
		}
	}
	return "", false
}

func slogName(value any) (string, bool) {
	switch value := value.(type) {
	case string:
		return value, true
	case valueOverflow:
		return string(value), true
	default:
		return "", false
	}
}

func (w *attrWalk) redactAttrValue(value slog.Value) (slog.Value, bool) {
	switch value.Kind() {
	case slog.KindString:
		return w.guardValue(w.slogText(value.String()))
	case slog.KindAny:
		return w.guardValue(w.redactSlogAny(value.Any()))
	default:
		if w.matchesPlainValue(value) || !w.safeWire(value) {
			return w.maskValue(nil)
		}
		return value, true
	}
}

func (w *attrWalk) matchesPlainValue(value slog.Value) bool {
	if w.redactor == nil || w.redactor.matcher == nil {
		return false
	}
	if value.Kind() == slog.KindTime {
		zone, _ := value.Time().Zone()
		if len(zone) > maxValueBytes {
			return true
		}
	}
	return w.redactor.ContainsValue(value.String())
}

func (w *attrWalk) redactSlogAny(value any) any {
	if w.wire.mode == slogCustom {
		return w.redactor.redactValue(value)
	}
	mask := valueTextMask{value: w.configuredSlogMask(), jsonCost: w.wire.mask.jsonCost}
	result := w.redactor.walkValue(value, slogRenderScratch, mask)
	if safe, ok := safeSlogValue(result); ok && len(w.wire.encode(safe)) > maxValueBytes {
		return w.redactor.valueMarkerWith(maxValueBytes, w.configuredSlogMask)
	}
	return result
}

func safeSlogValue(value any) (slog.Value, bool) {
	if _, omitted := value.(valueOmitted); omitted {
		return slog.Value{}, false
	}
	return slog.AnyValue(value), true
}

// Charge later LogValue calls separately so a chain cannot bypass the node budget.
func (w *attrWalk) resolve(v slog.Value) (slog.Value, bool) {
	for step := 0; v.Kind() == slog.KindLogValuer; step++ {
		if step > 0 && !w.visit() {
			return v, false
		}
		v = logValueStep(v.LogValuer())
	}
	return v, true
}

func logValueStep(valuer slog.LogValuer) (value slog.Value) {
	defer func() {
		if recover() != nil {
			value = slog.StringValue("LogValue panicked")
		}
	}()
	return valuer.LogValue()
}
