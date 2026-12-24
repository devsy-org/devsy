package redact

import (
	"log/slog"
	"slices"
	"strings"
)

type slogMember struct {
	name      string
	value     slog.Value
	children  []slogMember
	generated bool
	group     bool
	present   bool
}

type slogNames struct {
	natural  map[string]bool
	reserved map[string]bool
	used     map[string]bool
	suffixes map[string]int
}

func newSlogNames(members []slogMember) *slogNames {
	names := &slogNames{
		natural:  make(map[string]bool),
		reserved: make(map[string]bool),
		used:     make(map[string]bool),
		suffixes: make(map[string]int),
	}
	names.reserve(members)
	return names
}

func (n *slogNames) reserve(members []slogMember) {
	for _, member := range members {
		if member.group && member.name == "" {
			n.reserve(member.children)
			continue
		}
		n.reserved[member.name] = true
		if !member.generated {
			n.natural[member.name] = true
		}
	}
}

func (s slogScope) needsAlias(member slogMember) bool {
	if member.generated {
		return s.conflicts(member, member.name)
	}
	return s.renamed && !member.group && s.textConflict(member, member.name)
}

func (s slogScope) conflicts(member slogMember, name string) bool {
	n := s.names
	if n.natural[name] || n.used[name] {
		return true
	}
	return s.textConflict(member, name)
}

func (s slogScope) textConflict(member slogMember, name string) bool {
	if s.text == nil {
		return false
	}
	path, ok := textSlogPath(s.path, name)
	return ok && s.text.overlaps(path, member.group)
}

func (s slogScope) aliasHistory(member slogMember) (map[string]int, string) {
	if s.text != nil {
		if path, ok := textSlogPath(s.path, member.name); ok {
			return s.text.suffixes, path
		}
	}
	return s.names.suffixes, member.name
}

type slogScope struct {
	path    string
	names   *slogNames
	text    *slogTextNames
	check   bool
	renamed bool
}

type slogTextNames struct {
	paths    []string
	used     map[string]bool
	emitted  [][]string
	suffixes map[string]int
}

func (n *slogTextNames) collect(members []slogMember, path string) {
	for _, member := range members {
		if !member.generated {
			n.collectMember(member, path)
		}
	}
}

func (n *slogTextNames) collectMember(member slogMember, path string) {
	if !member.group || member.name != "" {
		var ok bool
		if path, ok = textSlogPath(path, member.name); !ok {
			return
		}
	}
	if member.group {
		n.collect(member.children, path)
	} else {
		n.paths = append(n.paths, path)
	}
}

func (n slogTextNames) overlaps(path string, group bool) bool {
	if n.used[path] {
		return true
	}
	if _, found := slices.BinarySearch(n.paths, path); found {
		return true
	}
	if !group {
		return false
	}
	prefix := path + "."
	if hasSlogPrefix(n.paths, prefix) {
		return true
	}
	return slices.ContainsFunc(n.emitted, func(paths []string) bool {
		return hasSlogPrefix(paths, prefix)
	})
}

func hasSlogPrefix(paths []string, prefix string) bool {
	i, _ := slices.BinarySearch(paths, prefix)
	return i < len(paths) && strings.HasPrefix(paths[i], prefix)
}

func (n *slogTextNames) remember(path string) {
	if n.used[path] {
		return
	}
	n.used[path] = true
	if _, known := slices.BinarySearch(n.paths, path); !known {
		n.addEmitted(path)
	}
}

// Merge sorted runs only at equal sizes so inserts do not shift all existing paths.
func (n *slogTextNames) addEmitted(path string) {
	pending := []string{path}
	for i, run := range n.emitted {
		if run == nil {
			n.emitted[i] = pending
			return
		}
		pending = mergeSlogPaths(run, pending)
		n.emitted[i] = nil
	}
	n.emitted = append(n.emitted, pending)
}

func mergeSlogPaths(a, b []string) []string {
	out := make([]string, 0, len(a)+len(b))
	for len(a) != 0 && len(b) != 0 {
		if a[0] < b[0] {
			out, a = append(out, a[0]), a[1:]
		} else {
			out, b = append(out, b[0]), b[1:]
		}
	}
	return append(append(out, a...), b...)
}

func (w *attrWalk) rootAttrs(members []slogMember) []slog.Attr {
	scope := slogScope{names: newSlogNames(members)}
	if w.wire.mode != slogCustom {
		for _, key := range [...]string{slog.TimeKey, slog.LevelKey, slog.MessageKey, slog.SourceKey} {
			scope.names.used[key] = true
		}
	}
	if w.wire.mode == slogText {
		scope.text = &slogTextNames{used: make(map[string]bool), suffixes: make(map[string]int)}
		scope.text.collect(members, "")
		slices.Sort(scope.text.paths)
	}
	return w.attrs(members, scope).attrs
}

type slogOutput struct {
	attrs []slog.Attr
	bytes int
}

func (w *attrWalk) attrs(members []slogMember, scope slogScope) slogOutput {
	out := slogOutput{attrs: make([]slog.Attr, 0, len(members)), bytes: 2}
	for _, member := range members {
		if attr, groupBytes, ok := w.memberAttr(member, scope); ok {
			w.addSlogAttr(&out, attr, groupBytes, scope.check)
		}
	}
	return out
}

func (w *attrWalk) addSlogAttr(out *slogOutput, attr slog.Attr, groupBytes int, check bool) {
	if check && out.bytes <= sanitizeJSONRendered {
		out.bytes += w.jsonSlogMemberSize(attr, groupBytes)
		if len(out.attrs) != 0 {
			out.bytes++
		}
	}
	out.attrs = append(out.attrs, attr)
}

func (w *attrWalk) memberAttr(member slogMember, scope slogScope) (slog.Attr, int, bool) {
	if member.group && member.name == "" {
		return w.finishSlogGroup("", w.attrs(member.children, w.groupScope(scope)), scope)
	}
	name, ok := w.claimSlogName(member, scope)
	if !ok {
		return slog.Attr{}, 0, false
	}
	path, ok := w.appendPath(scope.path, name)
	if !ok {
		return slog.Attr{}, 0, false
	}
	if member.group {
		nested := slogScope{
			path: path, names: newSlogNames(member.children), text: scope.text,
			renamed: scope.text != nil && (scope.renamed || member.generated),
		}
		return w.finishSlogGroup(name, w.attrs(member.children, w.groupScope(nested)), scope)
	}
	return w.finishSlogLeaf(newNamedSlogAttr(name, member.value), scope, path)
}

func (w *attrWalk) claimSlogName(member slogMember, scope slogScope) (string, bool) {
	if scope.needsAlias(member) {
		return w.slogAlias(member, scope)
	}
	scope.names.used[member.name] = true
	return member.name, true
}

func (w *attrWalk) slogAlias(member slogMember, scope slogScope) (string, bool) {
	history, key := scope.aliasHistory(member)
	name, number, ok := findKeyAlias(member.name, history[key], func(_ int, size int) bool {
		if w.aliasLeft == 0 || len(member.name)+size > maxValueBytes {
			return false
		}
		w.aliasLeft--
		return true
	}, func(name string) bool { return w.fitsSlogAlias(member, scope, name) })
	history[key] = number
	if ok {
		scope.names.reserved[name], scope.names.used[name] = true, true
	}
	return name, ok
}

func (w *attrWalk) fitsSlogAlias(member slogMember, scope slogScope, name string) bool {
	if scope.names.reserved[name] || scope.conflicts(member, name) || !w.safeName(name) {
		return false
	}
	_, ok := w.appendPath(scope.path, name)
	return ok
}

func (s slogScope) rememberTextName(path string) {
	if s.text != nil {
		s.text.remember(path)
	}
}

func newNamedSlogAttr(name string, value slog.Value) slog.Attr {
	attr := slog.Attr{Value: value}
	attr.Key = name
	return attr
}

type slogBinding struct {
	prev    *slogBinding
	members []slogMember
	group   slogMember
}

func prependSlogBindings(bindings *slogBinding, tail []slogMember) []slogMember {
	if bindings == nil {
		return tail
	}
	var chain []*slogBinding
	for step := bindings; step != nil; step = step.prev {
		chain = append(chain, step)
	}
	return mergeSlogBindings(chain, tail)
}

func mergeSlogBindings(chain []*slogBinding, tail []slogMember) []slogMember {
	var members []slogMember
	for i, step := range slices.Backward(chain) {
		if step.group.present {
			group := step.group
			group.children = mergeSlogBindings(chain[:i], tail)
			return append(members, group)
		}
		members = append(members, step.members...)
	}
	return append(members, tail...)
}
