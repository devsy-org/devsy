package redact

import "log/slog"

func (w *attrWalk) groupScope(scope slogScope) slogScope {
	scope.check = w.checkSlogGroups()
	return scope
}

func (w *attrWalk) checkSlogGroups() bool {
	return w.wire.mode == slogJSON && w.redactor != nil && w.redactor.matcher != nil
}

func (w *attrWalk) jsonSlogMemberSize(attr slog.Attr, groupBytes int) int {
	size := groupBytes
	if attr.Value.Kind() != slog.KindGroup {
		size = len(w.wire.encode(attr.Value))
	} else if attr.Key == "" {
		return size - 2
	}
	return size + 1 + len(w.wire.encode(slog.StringValue(attr.Key)))
}

func (w *attrWalk) finishSlogGroup(
	name string,
	out slogOutput,
	scope slogScope,
) (slog.Attr, int, bool) {
	if len(out.attrs) == 0 {
		return slog.Attr{}, 0, false
	}
	attr := newNamedSlogAttr(name, slog.GroupValue(out.attrs...))
	if !w.checkSlogGroups() {
		return attr, 0, true
	}
	if out.bytes > sanitizeJSONRendered {
		if name == "" && scope.check {
			return attr, out.bytes, true
		}
		return w.replaceSlogGroup(name, scope, valueOverflow(""))
	}
	if w.unsafeSlogJSONMember(attr) {
		return w.replaceSlogGroup(name, scope, nil)
	}
	return attr, out.bytes, true
}

func (w *attrWalk) unsafeSlogJSONMember(attr slog.Attr) bool {
	part := w.slogJSONFragment(attr)
	if attr.Value.Kind() == slog.KindGroup {
		return part == "" || w.redactor.matchesRawJSON(part)
	}
	return part == "" || w.redactor.ContainsValue(part)
}

func (w *attrWalk) slogJSONFragment(attr slog.Attr) string {
	value := w.wire.encode(attr.Value)
	if value == "" {
		return ""
	}
	if attr.Key == "" && attr.Value.Kind() == slog.KindGroup {
		return value[1 : len(value)-1]
	}
	key := w.wire.encode(slog.StringValue(attr.Key))
	if key == "" {
		return ""
	}
	return key + ":" + value
}

func (w *attrWalk) replaceSlogGroup(
	name string,
	scope slogScope,
	cause any,
) (slog.Attr, int, bool) {
	if name == "" {
		marker := w.exhaustedName()
		if !marker.present {
			return slog.Attr{}, 0, false
		}
		var ok bool
		if name, ok = w.claimSlogName(marker, scope); !ok || !w.safeName(name) {
			return slog.Attr{}, 0, false
		}
	}
	attr, ok := w.maskSlogMember(name, scope, "", cause)
	return attr, 0, ok
}

func (w *attrWalk) finishSlogLeaf(
	attr slog.Attr,
	scope slogScope,
	path string,
) (slog.Attr, int, bool) {
	if w.unsafeSlogLeaf(attr, scope, path) {
		var ok bool
		if attr, ok = w.maskSlogMember(attr.Key, scope, path, attr.Value.Any()); !ok {
			return slog.Attr{}, 0, false
		}
	}
	scope.rememberTextName(path)
	return attr, 0, true
}

func (w *attrWalk) maskSlogMember(
	name string,
	scope slogScope,
	path string,
	cause any,
) (slog.Attr, bool) {
	for _, mask := range [...]string{w.configuredSlogMask(), defaultMask} {
		if value, ok := w.checkedSlogMask(mask, cause); ok {
			attr := newNamedSlogAttr(name, value)
			if !w.unsafeSlogLeaf(attr, scope, path) {
				return attr, true
			}
		}
	}
	return slog.Attr{}, false
}

func (w *attrWalk) unsafeSlogLeaf(attr slog.Attr, scope slogScope, path string) bool {
	if w.redactor == nil || w.redactor.matcher == nil {
		return false
	}
	switch w.wire.mode {
	case slogJSON:
		return w.unsafeSlogJSONMember(attr)
	case slogText:
		return w.unsafeSlogTextMember(attr, scope.path, path)
	default:
		return false
	}
}
