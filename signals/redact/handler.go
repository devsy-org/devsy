package redact

import (
	"context"
	"fmt"
	"log/slog"
)

// NewHandler wraps next to redact log messages, attributes and group names.
// A nil Redactor still applies credential rules. Byte checks use the exact
// output of stock *slog.JSONHandler and *slog.TextHandler without ReplaceAttr.
// A downstream ReplaceAttr or custom handler can reformat output beyond
// what NewHandler can verify. Wrap before binding any attributes or groups.
//
// The guard can rename a JSON key when its HTML-escaped form matches a
// registered value, even if the handler does not emit that form. It can mask
// a Text value when its JSON list form matches a registered value. It can
// omit a safe Text child under a group name containing whitespace when the
// quoted group prefix matches a registered value. Each case errs toward
// redaction and never toward disclosure.
//
// A record is withheld only if its message and every fallback, including
// the default mask and the empty message, fail the guard.
// Record time, level and program counter pass through as metadata. Downstream
// errors are wrapped and returned, not logged.
func NewHandler(next slog.Handler, r *Redactor) slog.Handler {
	h := &redactingHandler{next: next, r: r, withLeft: maxAttrNodes}
	switch next.(type) {
	case *slog.JSONHandler:
		h.mode = slogJSON
	case *slog.TextHandler:
		h.mode = slogText
	}
	h.mask = newSlogMask(r, h.mode)
	if h.mode != slogCustom && r != nil && h.mask.value != r.Mask() {
		copy := *r
		copy.mask = h.mask.value
		h.r = &copy
	}
	return h
}

type redactingHandler struct {
	next     slog.Handler
	r        *Redactor
	bindings *slogBinding
	mode     slogFormat
	mask     slogMask
	withLeft int
	input    slogInputScope
	spent    bool
}

func (h *redactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *redactingHandler) Handle(ctx context.Context, record slog.Record) error {
	walk := h.attrWalk(ctx, maxAttrNodes)
	message, ok := walk.message(record.Message)
	if !ok {
		return nil
	}
	out := slog.NewRecord(record.Time, record.Level, message, record.PC)
	members := make([]slogMember, 0, min(record.NumAttrs(), maxAttrNodes+1))
	record.Attrs(func(a slog.Attr) bool {
		if member := walk.shaped(a, h.input); member.present {
			members = append(members, member)
		}
		return !walk.marked
	})
	members = prependSlogBindings(h.bindings, members)
	out.AddAttrs(walk.rootAttrs(members)...)
	if err := h.next.Handle(ctx, out); err != nil {
		return fmt.Errorf("handle redacted log record: %w", err)
	}
	return nil
}

func (h *redactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 || h.spent {
		return h
	}
	child := *h
	walk := h.attrWalk(context.Background(), h.withLeft)
	out := walk.groupAttrs(attrs, h.input)
	child.withLeft, child.spent = max(walk.left, 0), walk.marked
	child.bind(walk, out)
	return &child
}

func (h *redactingHandler) WithGroup(name string) slog.Handler {
	if name == "" || (h.spent && h.input.sensitive) {
		return h
	}
	child := *h
	if h.spent {
		child.input.sensitive = true
		return &child
	}
	if h.input.depth >= maxGroupDepth || h.withLeft <= 0 {
		child.input.sensitive = true
		return child.exhaustGroup()
	}
	return child.allowedGroup(name)
}

func (h *redactingHandler) allowedGroup(name string) slog.Handler {
	h.input = h.input.withName(h.mode, name)
	h.withLeft--
	if len(name) > maxValueBytes {
		return h
	}
	walk := h.attrWalk(context.Background(), h.withLeft)
	if safe, ok := walk.redactAttrName(name, false); ok {
		h.bindGroup(name, safe)
	} else {
		h.input.sensitive = true
	}
	return h
}

func (h *redactingHandler) bindGroup(original, name string) {
	h.input.depth++
	if h.mode == slogCustom {
		h.next = h.next.WithGroup(name)
		return
	}
	group := slogMember{name: name, group: true, generated: name != original, present: true}
	h.bindings = &slogBinding{prev: h.bindings, group: group}
}

func (h *redactingHandler) bind(walk *attrWalk, members []slogMember) {
	if len(members) == 0 {
		return
	}
	if h.mode == slogCustom {
		attrs := walk.rootAttrs(members)
		if len(attrs) != 0 {
			h.next = h.next.WithAttrs(attrs)
		}
		return
	}
	// Stock handlers preformat bound fields. Keep their safe values here so
	// future fields can reserve original names before aliases are assigned.
	h.bindings = &slogBinding{prev: h.bindings, members: members}
}

func (h *redactingHandler) exhaustGroup() slog.Handler {
	h.spent = true
	walk := h.attrWalk(context.Background(), 0)
	if marker := walk.exhausted(); marker.present {
		h.bind(walk, []slogMember{marker})
	}
	return h
}

func (h *redactingHandler) attrWalk(ctx context.Context, left int) *attrWalk {
	wire := newSlogWire(ctx, h.mode)
	wire.mask = h.mask
	return &attrWalk{redactor: h.r, wire: wire, left: left, aliasLeft: maxAliasTries}
}

func (w *attrWalk) shaped(a slog.Attr, scope slogInputScope) slogMember {
	if !w.visit() {
		return w.exhausted()
	}
	scope = scope.withName(w.wire.mode, a.Key)
	value, ok := w.resolveSlogAttr(a.Value, scope.sensitive)
	if !ok {
		return w.exhausted()
	}
	a.Value = value
	if a.Equal(slog.Attr{}) {
		return slogMember{}
	}
	return w.redactShaped(a, scope)
}

type slogInputScope struct {
	path      string
	depth     int
	sensitive bool
}

func (s slogInputScope) withName(mode slogFormat, name string) slogInputScope {
	if s.sensitive || len(name) > maxValueBytes || credentialKey(name) {
		s.sensitive = true
		return s
	}
	if mode == slogText && name != "" {
		path, ok := textSlogPath(s.path, name)
		s.sensitive = !ok || (s.path != "" && credentialKey(path))
		s.path = path
	}
	return s
}

func (w *attrWalk) resolveSlogAttr(value slog.Value, sensitive bool) (slog.Value, bool) {
	if sensitive && value.Kind() == slog.KindLogValuer {
		return slog.StringValue(""), true
	}
	return w.resolve(value)
}

func (w *attrWalk) redactShaped(a slog.Attr, scope slogInputScope) slogMember {
	group := a.Value.Kind() == slog.KindGroup
	name, ok := w.redactAttrName(a.Key, !group)
	if !ok {
		return slogMember{}
	}
	member := slogMember{name: name, generated: name != a.Key, present: true}
	if group && scope.depth < maxGroupDepth && len(a.Key) <= maxValueBytes {
		member.group = true
		scope.depth++
		member.children = w.groupAttrs(a.Value.Group(), scope)
		return member
	}
	if scope.sensitive || group {
		member.value, member.present = w.maskValue(nil)
	} else {
		member.value, member.present = w.redactAttrValue(a.Value)
	}
	return member
}

func (w *attrWalk) groupAttrs(attrs []slog.Attr, scope slogInputScope) []slogMember {
	out := make([]slogMember, 0, min(len(attrs), max(w.left, 0)+1))
	for _, attr := range attrs {
		safe := w.shaped(attr, scope)
		if safe.present {
			out = append(out, safe)
		}
		if w.marked {
			break
		}
	}
	return out
}
