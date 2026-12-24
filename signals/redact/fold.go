package redact

// foldMatcher finds percent-encoded forms of registered values whose escape
// hex digits are written in either case, one digit at a time. It reads the
// text as tokens: a %HH escape is one token and every other byte is its own, so
// a match starts and ends between tokens and never splits an escape of the text.
// Forms written in all upper or all lower case are also in the exact matcher,
// which has no such limit.
type foldMatcher struct {
	root *automaton
}

const escapeToken = 256

// foldState is a position in the token automaton. pend holds the bytes of an
// escape that is not complete yet.
type foldState struct {
	node    uint32
	pend    [2]byte
	pending uint8
	// fresh is true when the last byte ended a token.
	fresh bool
}

func newFoldMatcher(values []string, folded foldedSet) *foldMatcher {
	builder := newTrieBuilder()
	found := false
	for _, value := range values {
		if _, ok := folded[value]; !ok {
			continue
		}
		if tokens, escapes := tokenize(value); escapes {
			builder.add(tokens)
			found = true
		}
	}
	if !found {
		return nil
	}
	return &foldMatcher{root: builder.build(2*escapeToken, true)}
}

// tokenize reads a form left to right and reports whether it has an escape.
func tokenize(form string) ([]uint16, bool) {
	tokens := make([]uint16, 0, len(form))
	escapes := false
	for i := 0; i < len(form); {
		if form[i] == '%' && i+2 < len(form) && isHexDigit(form[i+1]) && isHexDigit(form[i+2]) {
			tokens = append(
				tokens,
				escapeToken+uint16(hexNibble(form[i+1])<<4|hexNibble(form[i+2])),
			)
			escapes = true
			i += 3
			continue
		}
		tokens = append(tokens, uint16(form[i]))
		i++
	}
	return tokens, escapes
}

func hexNibble(c byte) byte {
	switch {
	case c >= 'a':
		return c - 'a' + 10
	case c >= 'A':
		return c - 'A' + 10
	}
	return c - '0'
}

func (m *foldMatcher) step(state uint32, key uint16) uint32 {
	return m.root.next(state, key)
}

// advance reads one byte. An escape waits in pend until its second digit
// arrives; a byte that cannot continue it makes the held bytes plain tokens.
func (m *foldMatcher) advance(s foldState, value byte) foldState {
	switch {
	case s.pending == 1 && isHexDigit(value):
		s.pend[1], s.pending, s.fresh = value, 2, false
		return s
	case s.pending == 2 && isHexDigit(value):
		key := escapeToken + uint16(hexNibble(s.pend[1])<<4|hexNibble(value))
		s.node, s.pending, s.fresh = m.step(s.node, key), 0, true
		return s
	}
	s = m.release(s)
	if value == '%' {
		s.pend[0], s.pending, s.fresh = value, 1, false
		return s
	}
	s.node, s.fresh = m.step(s.node, uint16(value)), true
	return s
}

// release turns the held bytes of an unfinished escape into plain tokens.
func (m *foldMatcher) release(s foldState) foldState {
	switch s.pending {
	case 1:
		s.node = m.step(s.node, '%')
	case 2:
		s.node = m.step(m.step(s.node, '%'), uint16(s.pend[1]))
	}
	s.pending = 0
	return s
}

// addLengths records the forms that start before cut, longest per start.
func (m *foldMatcher) addLengths(lengths []int, text string, cut int) []int {
	state := foldState{}
	for i := range len(text) {
		state = m.advance(state, text[i])
		if !state.fresh {
			continue
		}
		for found := m.root.output[state.node]; found != 0; found = m.root.output[m.root.failure[found]] {
			size := int(m.root.terminal[found])
			if start := i + 1 - size; start < cut {
				lengths = recordMatchLength(lengths, start, size)
			}
		}
	}
	return lengths
}
