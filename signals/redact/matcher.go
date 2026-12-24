package redact

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

type byteMatcher struct {
	forward *automaton
	reverse *automaton
	// fold finds percent-encoded forms written with mixed-case escapes. It is
	// nil when no registered value has a percent-encoded form.
	fold *foldMatcher
}

func escapedForms(value string) []string {
	forms := []string{strconv.Quote(value), strconv.QuoteToASCII(value)}
	for _, escapeHTML := range []bool{true, false} {
		var buffer bytes.Buffer
		encoder := json.NewEncoder(&buffer)
		encoder.SetEscapeHTML(escapeHTML)
		if encoder.Encode(value) == nil {
			forms = append(forms, strings.TrimSuffix(buffer.String(), "\n"))
		}
	}
	for i, form := range forms {
		forms[i] = form[1 : len(form)-1]
	}
	return forms
}

func newByteMatcher(values []string, folded foldedSet) *byteMatcher {
	return &byteMatcher{
		forward: newAutomaton(values, false),
		reverse: newAutomaton(values, true),
		fold:    newFoldMatcher(values, folded),
	}
}

func newAutomaton(values []string, reverse bool) *automaton {
	builder := newTrieBuilder()
	var tokens []uint16
	for _, value := range values {
		tokens = tokens[:0]
		for i := range len(value) {
			index := i
			if reverse {
				index = len(value) - 1 - i
			}
			tokens = append(tokens, uint16(value[index]))
		}
		builder.add(tokens)
	}
	return builder.build(256, false)
}

func (r *Redactor) matchLengths(value string, cut int) []int {
	if r == nil {
		return nil
	}
	return matchLengthsWith(r.matcher, value, cut)
}

func matchLengthsWith(matcher *byteMatcher, value string, cut int) []int {
	if matcher == nil || cut == 0 {
		return nil
	}
	root := matcher.reverse
	state := uint32(0)
	var lengths []int
	for index := len(value) - 1; index >= 0; index-- {
		state = root.next(state, uint16(value[index]))
		if longest := root.longest[state]; index < cut && longest != 0 {
			lengths = recordMatchLength(lengths, index, int(longest))
		}
	}
	if matcher.fold != nil {
		lengths = matcher.fold.addLengths(lengths, value, cut)
	}
	return lengths
}

func recordMatchLength(lengths []int, index, length int) []int {
	if len(lengths) <= index {
		lengths = append(lengths, make([]int, index+1-len(lengths))...)
	}
	lengths[index] = max(lengths[index], length)
	return lengths
}

// matchScan is the position of a forward scan in both automata, with the two
// lengths the callers ask for kept beside it. A zero matchScan has not started.
type matchScan struct {
	exact   uint32
	fold    foldState
	started bool
	ending  uint32
	partial uint32
}

func (m *byteMatcher) start() matchScan {
	return matchScan{started: true}
}

func (m *byteMatcher) advance(scan matchScan, value byte) matchScan {
	scan.exact = m.forward.next(scan.exact, uint16(value))
	scan.ending = m.forward.longest[scan.exact]
	scan.partial = m.forward.proper[scan.exact]
	if m.fold == nil {
		return scan
	}
	scan.fold = m.fold.advance(scan.fold, value)
	if scan.fold.fresh {
		scan.ending = max(scan.ending, m.fold.root.longest[scan.fold.node])
	}
	foldProper := m.fold.root.proper[scan.fold.node] + uint32(scan.fold.pending)
	scan.partial = max(scan.partial, foldProper)
	return scan
}

// longest is the length of the longest registered form that ends at the byte
// just read.
func (s matchScan) longest() int { return int(s.ending) }

// proper is how many trailing bytes could still begin a registered form.
func (s matchScan) proper() int { return int(s.partial) }
