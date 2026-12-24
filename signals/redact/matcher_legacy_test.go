package redact

// The matcher as it was before the compact rewrite, kept as the oracle for
// the differential test. Do not change it.

type legacyMatcher struct {
	forward *legacyNode
	reverse *legacyNode
	// fold finds percent-encoded forms written with mixed-case escapes. It is
	// nil when no registered value has a percent-encoded form.
	fold *legacyFold
}

type legacyEdge struct {
	key  byte
	node *legacyNode
}

const legacyEdgeScan = 8

type legacyNode struct {
	// children is the build-time map. After build, nodes with few children
	// keep them in edges, which a linear scan reads faster than a map.
	children map[byte]*legacyNode
	edges    []legacyEdge
	failure  *legacyNode
	depth    int
	terminal int
	longest  int
	proper   int
	// rootTable replaces the map lookup at the root, where almost every byte
	// of ordinary text lands.
	rootTable *[256]*legacyNode
}

func legacyAutomaton(values []string, reverse bool) *legacyNode {
	root := &legacyNode{}
	for _, value := range values {
		legacyInsert(root, value, reverse)
	}
	queue := legacyLink(root, root)
	for index := 0; index < len(queue); index++ {
		queue = append(queue, legacyLink(root, queue[index])...)
	}
	root.rootTable = new([256]*legacyNode)
	for key, child := range root.children {
		root.rootTable[key] = child
	}
	root.freeze()
	for _, node := range queue {
		node.freeze()
	}
	return root
}

// legacyLink sets failure links and outputs for the children of parent.
func legacyLink(root, parent *legacyNode) []*legacyNode {
	linked := make([]*legacyNode, 0, len(parent.children))
	for key, child := range parent.children {
		child.failure = legacyFailure(root, parent, key)
		child.legacyOutputs()
		linked = append(linked, child)
	}
	return linked
}

func legacyFailure(root, parent *legacyNode, key byte) *legacyNode {
	if parent == root {
		return root
	}
	return legacyTransition(root, parent.failure, key)
}

func (n *legacyNode) freeze() {
	if len(n.children) == 0 || len(n.children) > legacyEdgeScan {
		return
	}
	n.edges = make([]legacyEdge, 0, len(n.children))
	for key, child := range n.children {
		n.edges = append(n.edges, legacyEdge{key, child})
	}
	n.children = nil
}

func (n *legacyNode) step(value byte) *legacyNode {
	if n.children != nil {
		return n.children[value]
	}
	for _, edge := range n.edges {
		if edge.key == value {
			return edge.node
		}
	}
	return nil
}

func legacyInsert(root *legacyNode, value string, reverse bool) {
	current := root
	for i := range len(value) {
		index := i
		if reverse {
			index = len(value) - 1 - i
		}
		current = current.insertLegacy(value[index])
	}
	current.terminal = len(value)
}

func (n *legacyNode) insertLegacy(key byte) *legacyNode {
	if n.children == nil {
		n.children = make(map[byte]*legacyNode)
	}
	next := n.children[key]
	if next == nil {
		next = &legacyNode{depth: n.depth + 1}
		n.children[key] = next
	}
	return next
}

func (n *legacyNode) legacyOutputs() {
	n.longest = max(n.terminal, n.failure.longest)
	n.proper = n.failure.proper
	if len(n.children) != 0 {
		n.proper = n.depth
	}
}

func legacyTransition(root, state *legacyNode, value byte) *legacyNode {
	if state == root && root.rootTable != nil {
		if next := root.rootTable[value]; next != nil {
			return next
		}
		return root
	}
	for state != root && state.step(value) == nil {
		state = state.failure
	}
	if next := state.step(value); next != nil {
		return next
	}
	return root
}

func legacyLengths(matcher *legacyMatcher, value string, cut int) []int {
	if matcher == nil || cut == 0 {
		return nil
	}
	root := matcher.reverse
	state := root
	var lengths []int
	for index := len(value) - 1; index >= 0; index-- {
		state = legacyTransition(root, state, value[index])
		if index < cut && state.longest != 0 {
			lengths = recordMatchLength(lengths, index, state.longest)
		}
	}
	if matcher.fold != nil {
		lengths = matcher.fold.addLengths(lengths, value, cut)
	}
	return lengths
}

// legacyScan is the position of a forward scan in both automata.
type legacyScan struct {
	exact *legacyNode
	fold  legacyFoldState
}

func (m *legacyMatcher) start() legacyScan {
	scan := legacyScan{exact: m.forward}
	if m.fold != nil {
		scan.fold = legacyFoldState{node: m.fold.root}
	}
	return scan
}

func (m *legacyMatcher) advance(scan legacyScan, value byte) legacyScan {
	scan.exact = legacyTransition(m.forward, scan.exact, value)
	if m.fold != nil {
		scan.fold = m.fold.advance(scan.fold, value)
	}
	return scan
}

// longest is the length of the longest registered form that ends at the byte
// just read.
func (s legacyScan) longest() int {
	if s.fold.fresh {
		return max(s.exact.longest, s.fold.node.longest)
	}
	return s.exact.longest
}

// proper is how many trailing bytes could still begin a registered form.
func (s legacyScan) proper() int {
	if s.fold.node == nil {
		return s.exact.proper
	}
	return max(s.exact.proper, s.fold.node.proper+int(s.fold.pending))
}

// legacyFold finds percent-encoded forms of registered values whose escape
// hex digits are written in either case, one digit at a time. It reads the
// text as tokens: a %HH escape is one token and every other byte is its own, so
// a match starts and ends between tokens and never splits an escape of the text.
// Forms written in all upper or all lower case are also in the exact matcher,
// which has no such limit.
type legacyFold struct {
	root *legacyToken
}

type legacyTokenEdge struct {
	key  uint16
	node *legacyToken
}

type legacyToken struct {
	children map[uint16]*legacyToken
	edges    []legacyTokenEdge
	failure  *legacyToken
	// output is the nearest node on the failure chain, this one included,
	// where a form ends.
	output   *legacyToken
	table    *[512]*legacyToken
	depth    int
	terminal int
	longest  int
	proper   int
}

// legacyFoldState is a position in the token automaton. pend holds the bytes of an
// escape that is not complete yet.
type legacyFoldState struct {
	node    *legacyToken
	pend    [2]byte
	pending uint8
	// fresh is true when the last byte ended a token.
	fresh bool
}

func newLegacyFold(values []string, folded foldedSet) *legacyFold {
	root := &legacyToken{}
	found := false
	for _, value := range values {
		if _, ok := folded[value]; !ok {
			continue
		}
		if tokens, escapes := tokenize(value); escapes {
			root.insert(tokens)
			found = true
		}
	}
	if !found {
		return nil
	}
	root.linkLegacy()
	return &legacyFold{root: root}
}

func (n *legacyToken) insert(tokens []uint16) {
	current := n
	for _, key := range tokens {
		if current.children == nil {
			current.children = make(map[uint16]*legacyToken)
		}
		next := current.children[key]
		if next == nil {
			width := 1
			if key >= escapeToken {
				width = 3
			}
			next = &legacyToken{depth: current.depth + width}
			current.children[key] = next
		}
		current = next
	}
	current.terminal = current.depth
}

func (n *legacyToken) child(key uint16) *legacyToken {
	if n.table != nil {
		return n.table[key]
	}
	if n.children != nil {
		return n.children[key]
	}
	for _, edge := range n.edges {
		if edge.key == key {
			return edge.node
		}
	}
	return nil
}

// link sets failure links breadth first, then replaces the build maps.
func (n *legacyToken) linkLegacy() {
	var queue []*legacyToken
	for _, child := range n.children {
		child.failure = n
		child.finish()
		queue = append(queue, child)
	}
	for index := 0; index < len(queue); index++ {
		node := queue[index]
		for key, child := range node.children {
			child.failure = legacyTokenStep(n, node.failure, key)
			child.finish()
			queue = append(queue, child)
		}
	}
	n.table = new([512]*legacyToken)
	for key, child := range n.children {
		n.table[key] = child
	}
	n.children = nil
	for _, node := range queue {
		node.freeze()
	}
}

func (n *legacyToken) finish() {
	n.longest = max(n.terminal, n.failure.longest)
	n.proper = n.failure.proper
	if len(n.children) != 0 {
		n.proper = n.depth
	}
	n.output = n.failure.output
	if n.terminal > 0 {
		n.output = n
	}
}

func (n *legacyToken) freeze() {
	if len(n.children) == 0 {
		return
	}
	n.edges = make([]legacyTokenEdge, 0, len(n.children))
	for key, child := range n.children {
		n.edges = append(n.edges, legacyTokenEdge{key, child})
	}
	n.children = nil
}

func legacyTokenStep(root, state *legacyToken, key uint16) *legacyToken {
	for state != root && state.child(key) == nil {
		state = state.failure
	}
	if next := state.child(key); next != nil {
		return next
	}
	return root
}

func (m *legacyFold) step(state *legacyToken, key uint16) *legacyToken {
	return legacyTokenStep(m.root, state, key)
}

// advance reads one byte. An escape waits in pend until its second digit
// arrives; a byte that cannot continue it makes the held bytes plain tokens.
func (m *legacyFold) advance(s legacyFoldState, value byte) legacyFoldState {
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
func (m *legacyFold) release(s legacyFoldState) legacyFoldState {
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
func (m *legacyFold) addLengths(lengths []int, text string, cut int) []int {
	state := legacyFoldState{node: m.root}
	for i := range len(text) {
		state = m.advance(state, text[i])
		if !state.fresh {
			continue
		}
		for found := state.node.output; found != nil; found = found.failure.output {
			if start := i + 1 - found.terminal; start < cut {
				lengths = recordMatchLength(lengths, start, found.terminal)
			}
		}
	}
	return lengths
}

func newLegacyMatcher(values []string, folded foldedSet) *legacyMatcher {
	return &legacyMatcher{
		forward: legacyAutomaton(values, false),
		reverse: legacyAutomaton(values, true),
		fold:    newLegacyFold(values, folded),
	}
}
