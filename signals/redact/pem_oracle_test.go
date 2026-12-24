package redact

import "strings"

// The oracle for private key blocks. It is a plain search that tries every
// start and rescans for every label, so it shares no code with pemMatcher.
// Production code does not use it, and it ignores the label length bound.
type oracleBlock struct {
	label string
	start int
	end   int
	open  bool
}

func oracleDashRun(text string, at int) int {
	n := 0
	for at+n < len(text) && text[at+n] == '-' {
		n++
	}
	return n
}

func oracleSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\v' || c == '\f' }

func oracleLabel(raw string) string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\v' || r == '\f'
	})
	label := []byte(strings.Join(fields, " "))
	for i, c := range label {
		if c >= 'A' && c <= 'Z' {
			label[i] = c + 'a' - 'A'
		}
	}
	return string(label)
}

// oracleKeywordEnd returns where the label starts for a marker whose dashes
// start at s, when the dashes, the keyword and a space follow.
func oracleKeywordEnd(text string, s int, keyword string) (int, bool) {
	run := oracleDashRun(text, s)
	if run < pemDashMin {
		return 0, false
	}
	k := s + run
	for k < len(text) && oracleSpace(text[k]) {
		k++
	}
	if k+len(keyword) > len(text) || !strings.EqualFold(text[k:k+len(keyword)], keyword) {
		return 0, false
	}
	k += len(keyword)
	return k + 1, k < len(text) && oracleSpace(text[k])
}

func oracleRunStart(text string, s, from int) bool {
	return text[s] == '-' && (s == from || text[s-1] != '-')
}

// oracleMarkerEnd is the offset after the four closing dashes at q and every
// dash that follows them, except a run of four or more dashes that leads into
// a BEGIN or END keyword, which belongs to the next marker.
func oracleMarkerEnd(text string, q int) int {
	end := q + pemDashMin
	run := end + oracleDashRun(text, end)
	if run-end >= pemDashMin {
		k := run
		for k < len(text) && oracleSpace(text[k]) {
			k++
		}
		for _, marker := range []pemMatcher{newPEMMatcher(false, ""), newPEMMatcher(true, "")} {
			keyword := marker.keyword()
			if k+len(keyword) <= len(text) && strings.EqualFold(text[k:k+len(keyword)], keyword) {
				return end
			}
		}
	}
	return run
}

// oracleMarker finds the first marker with the keyword at or after from whose
// normalized label passes accept. The block it returns ends where the marker
// ends.
func oracleMarker(
	text string,
	from int,
	keyword string,
	accept func(string) bool,
) (oracleBlock, bool) {
	for s := from; s < len(text); s++ {
		if !oracleRunStart(text, s, from) {
			continue
		}
		labelFrom, ok := oracleKeywordEnd(text, s, keyword)
		if !ok {
			continue
		}
		label, q, ok := oracleLabelAt(text, labelFrom)
		if !ok {
			continue
		}
		if !accept(label) {
			s = q - 1
			continue
		}
		return oracleBlock{label: label, start: s, end: oracleMarkerEnd(text, q)}, true
	}
	return oracleBlock{}, false
}

// oracleLabelAt returns the label that starts at from and the offset of the
// four dashes that close it.
func oracleLabelAt(text string, from int) (string, int, bool) {
	for q := from; q+pemDashMin <= len(text); q++ {
		if text[q] == '\n' || text[q] == '\r' {
			return "", 0, false
		}
		if text[q:q+pemDashMin] == pemDashes4 {
			return oracleLabel(text[from:q]), q, true
		}
	}
	return "", 0, false
}

func oraclePEMBlocks(text string) []oracleBlock {
	var blocks []oracleBlock
	for pos := 0; pos < len(text); {
		block, ok := oracleMarker(text, pos, "begin", pemPrivateLabel)
		if !ok {
			break
		}
		bodyStart, want := block.end, block.label
		block.end, block.open = len(text), true
		isWant := func(label string) bool { return label == want }
		if end, closed := oracleMarker(text, bodyStart, "end", isWant); closed {
			block.end, block.open = end.end, false
		}
		blocks = append(blocks, block)
		pos = block.end
	}
	return blocks
}

// oraclePEMOpen reports whether the text ends inside a block with no END line,
// and the label of that block.
func oraclePEMOpen(text string) (string, bool) {
	for _, block := range oraclePEMBlocks(text) {
		if block.open {
			return block.label, true
		}
	}
	return "", false
}
