package redact

import (
	"math"
	"slices"
)

// automaton is an Aho-Corasick automaton held in flat arrays indexed by node
// number, so a registered byte costs a few array slots and no allocation of its
// own. Node 0 is the root and is never the target of an edge, so 0 means "no
// node" in a transition table. The edges of node i are keys and to from
// first[i] up to first[i+1], sorted by key.
type automaton struct {
	first   []uint32
	keys    []uint16
	to      []uint32
	failure []uint32
	longest []uint32
	proper  []uint32
	// terminal and output are kept only when the caller lists every form that
	// ends at a node. output is the nearest node on the failure chain, this one
	// included, where a form ends, or 0.
	terminal  []uint32
	output    []uint32
	rootTable []uint32
}

// maxEdgeScan is the largest edge list that is read linearly.
const maxEdgeScan = 8

// trieBuilder is the build-time trie: child and sibling links in flat arrays,
// so building does not allocate per node either.
type trieBuilder struct {
	child    []uint32
	sibling  []uint32
	key      []uint16
	depth    []uint32
	terminal []uint32
}

// u32 converts an index. A trie has no more than 4 billion nodes, which a
// registration of that size could not hold in memory anyway.
func u32(n int) uint32 {
	if n < 0 || n > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(n)
}

func newTrieBuilder() *trieBuilder {
	return &trieBuilder{
		child: []uint32{0}, sibling: []uint32{0}, key: []uint16{0},
		depth: []uint32{0}, terminal: []uint32{0},
	}
}

// add inserts one form. A token at or above escapeToken is a %HH escape of
// three bytes; every other token is one byte.
func (b *trieBuilder) add(tokens []uint16) {
	current := uint32(0)
	for _, token := range tokens {
		next := b.find(current, token)
		if next == 0 {
			next = u32(len(b.key))
			width := uint32(1)
			if token >= escapeToken {
				width = 3
			}
			b.child = append(b.child, 0)
			b.sibling = append(b.sibling, b.child[current])
			b.key = append(b.key, token)
			b.depth = append(b.depth, b.depth[current]+width)
			b.terminal = append(b.terminal, 0)
			b.child[current] = next
		}
		current = next
	}
	b.terminal[current] = b.depth[current]
}

func (b *trieBuilder) find(node uint32, token uint16) uint32 {
	for c := b.child[node]; c != 0; c = b.sibling[c] {
		if b.key[c] == token {
			return c
		}
	}
	return 0
}

// build links the trie. width is the number of distinct tokens; outputs asks
// for the per-node form lists the token automaton needs.
func (b *trieBuilder) build(width int, outputs bool) *automaton {
	count := len(b.key)
	a := &automaton{
		first:   make([]uint32, count+1),
		keys:    make([]uint16, 0, count-1),
		to:      make([]uint32, 0, count-1),
		failure: make([]uint32, count),
		longest: make([]uint32, count),
		proper:  make([]uint32, count),
	}
	b.fillEdges(a)
	a.rootTable = make([]uint32, width)
	for e := a.first[0]; e < a.first[1]; e++ {
		a.rootTable[a.keys[e]] = a.to[e]
	}
	if outputs {
		a.terminal = b.terminal
		a.output = make([]uint32, count)
	}
	b.link(a)
	return a
}

type edgePair struct {
	key  uint16
	node uint32
}

func (b *trieBuilder) fillEdges(a *automaton) {
	var scratch []edgePair
	for node := range len(b.key) {
		a.first[node] = u32(len(a.keys))
		scratch = scratch[:0]
		for c := b.child[node]; c != 0; c = b.sibling[c] {
			scratch = append(scratch, edgePair{b.key[c], c})
		}
		slices.SortFunc(scratch, func(x, y edgePair) int { return int(x.key) - int(y.key) })
		for _, e := range scratch {
			a.keys = append(a.keys, e.key)
			a.to = append(a.to, e.node)
		}
	}
	a.first[len(b.key)] = u32(len(a.keys))
}

// link sets failure links and outputs breadth first.
func (b *trieBuilder) link(a *automaton) {
	queue := make([]uint32, 0, len(b.key)-1)
	for e := a.first[0]; e < a.first[1]; e++ {
		queue = append(queue, a.to[e])
	}
	for _, node := range queue {
		b.finish(a, node)
	}
	for index := 0; index < len(queue); index++ {
		node := queue[index]
		for e := a.first[node]; e < a.first[node+1]; e++ {
			child := a.to[e]
			a.failure[child] = a.next(a.failure[node], a.keys[e])
			b.finish(a, child)
			queue = append(queue, child)
		}
	}
}

func (b *trieBuilder) finish(a *automaton, node uint32) {
	failure := a.failure[node]
	a.longest[node] = max(b.terminal[node], a.longest[failure])
	a.proper[node] = a.proper[failure]
	if b.child[node] != 0 {
		a.proper[node] = b.depth[node]
	}
	if a.output != nil {
		a.output[node] = a.output[failure]
		if b.terminal[node] > 0 {
			a.output[node] = node
		}
	}
}

// edge is the target of the edge out of node on key, or 0.
func (a *automaton) edge(node uint32, key uint16) uint32 {
	lo, hi := a.first[node], a.first[node+1]
	if hi-lo > maxEdgeScan {
		if at, ok := slices.BinarySearch(a.keys[lo:hi], key); ok {
			return a.to[lo+u32(at)]
		}
		return 0
	}
	for e := lo; e < hi; e++ {
		if a.keys[e] == key {
			return a.to[e]
		}
	}
	return 0
}

// next is the state after reading key in state.
func (a *automaton) next(state uint32, key uint16) uint32 {
	for state != 0 {
		if target := a.edge(state, key); target != 0 {
			return target
		}
		state = a.failure[state]
	}
	return a.rootTable[key]
}
