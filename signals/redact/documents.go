package redact

import (
	"encoding/json"
	"slices"
	"strings"
)

type docKind uint8

const (
	docValid docKind = iota
	docMasked
)

type docSpan struct {
	start, end int
	kind       docKind
}

// scanDocuments finds JSON documents embedded in text. A candidate that is
// not valid JSON is skipped and scanning resumes just after its first byte,
// so documents nested in broken ones are still found. A candidate nested
// past maxScanDepth is masked to the end of the text.
func scanDocuments(text string) []docSpan {
	docs, _ := scanDocumentsWork(text)
	return docs
}

// scanDocumentsWork also reports the bytes the scanner read, which tests
// compare with the text size to catch quadratic behavior without timing.
func scanDocumentsWork(text string) ([]docSpan, int) {
	var docs []docSpan
	var scanner jsonScanner
	work, limit := 0, scanWorkLimit(len(text))
	for from := 0; from < len(text); {
		start := strings.IndexAny(text[from:], "{[")
		if start < 0 {
			break
		}
		start += from
		span, ok, scanned := scanDocument(&scanner, text, start)
		if work += scanned; work > limit {
			return append(docs, docSpan{start: start, end: len(text), kind: docMasked}), work
		}
		switch {
		case ok && span.kind == docMasked:
			return append(docs, span), work
		case ok:
			docs = append(docs, span)
			from = span.end
		default:
			from = start + 1
		}
	}
	return docs, work
}

// scanWorkLimit bounds the bytes all failed candidates may read. Each one can
// run to the end of the text, so without a bound a run of openers is
// quadratic. Past it the rest of the text is masked.
func scanWorkLimit(size int) int {
	return 4*size + 4096
}

func scanDocument(scanner *jsonScanner, text string, start int) (docSpan, bool, int) {
	scanner.reset()
	for i := start; i < len(text); i++ {
		switch scanner.feed(text[i]) {
		case statusDone:
			span := docSpan{start: start, end: i + 1}
			return span, json.Valid([]byte(text[start:span.end])), i + 1 - start
		case statusInvalid:
			if scanner.tooDeep {
				return docSpan{start: start, end: len(text), kind: docMasked}, true, i + 1 - start
			}
			return docSpan{}, false, i + 1 - start
		case statusIdle, statusOpen:
		}
	}
	return docSpan{}, false, len(text) - start
}

// redactDocuments redacts embedded JSON documents as JSON and the text
// between them as text. It reports false when text holds no document.
func (r *Redactor) redactDocuments(text string) (string, bool) {
	if !strings.ContainsAny(text, "{[") {
		return "", false
	}
	docs := dropDocumentsInPEM(text, scanDocuments(text))
	if len(docs) == 0 {
		return "", false
	}
	if r.matchCrossesDocuments(text, docs) {
		return r.Mask(), true
	}
	docs = r.documentsOutsideCredentials(text, docs)
	var out strings.Builder
	covered := 0
	for _, doc := range docs {
		out.WriteString(r.redactText(text[covered:doc.start]))
		out.WriteString(r.redactDocument(text[doc.start:doc.end], doc.kind))
		covered = doc.end
	}
	out.WriteString(r.redactText(text[covered:]))
	result := out.String()
	if r.matchesString(result) {
		return r.Mask(), true
	}
	return result, true
}

// dropDocumentsInPEM removes the documents that start inside a private key
// block, so the text rules mask the block whole and a JSON-looking line in its
// body cannot split it. A BEGIN line inside a document is part of that
// document and starts no block here.
func dropDocumentsInPEM(text string, docs []docSpan) []docSpan {
	var kept []docSpan
	next := 0
	for from := 0; ; {
		begin := nextPEMBegin(text, from)
		if begin < 0 {
			break
		}
		kept, next = keepDocumentsBefore(kept, docs, next, begin)
		if next < len(docs) && docs[next].start <= begin {
			from = docs[next].end
			continue
		}
		span, _ := pemBlock(text, begin)
		for next < len(docs) && docs[next].start < span.end {
			next++
		}
		from = span.end
	}
	return append(kept, docs[next:]...)
}

// keepDocumentsBefore appends the documents from index next that end at or
// before offset, and returns the index of the first one that does not.
func keepDocumentsBefore(kept, docs []docSpan, next, offset int) ([]docSpan, int) {
	for next < len(docs) && docs[next].end <= offset {
		kept = append(kept, docs[next])
		next++
	}
	return kept, next
}

// nextPEMBegin returns the offset of the first private key BEGIN marker at or
// after from, or -1.
func nextPEMBegin(text string, from int) int {
	if begun, ok := pemBeginFrom(text, from); ok {
		return begun.start
	}
	return -1
}

func (r *Redactor) documentsOutsideCredentials(text string, docs []docSpan) []docSpan {
	flags := ruleFlags{}
	if r != nil {
		flags = ruleFlags{folded: r.foldedHeaders}
	}
	spans := append(scanRuleSpans(text, flags), scanMalformedKeys(text)...)
	slices.SortFunc(spans, func(a, b matchSpan) int { return a.start - b.start })
	return keepUncoveredDocuments(docs, spans)
}

func keepUncoveredDocuments(docs []docSpan, spans []matchSpan) []docSpan {
	kept := docs[:0]
	covered, previousEnd := 0, 0
	for _, doc := range docs {
		// A span that starts at the first byte of a document covers it.
		for len(spans) != 0 && spans[0].start <= doc.start {
			if spans[0].start >= previousEnd {
				covered = max(covered, spans[0].end)
			}
			spans = spans[1:]
		}
		if covered <= doc.start || doc.kind == docMasked {
			kept = append(kept, doc)
			previousEnd = doc.end
		}
	}
	return kept
}

func (r *Redactor) redactDocument(doc string, kind docKind) string {
	if kind == docMasked {
		return r.Mask()
	}
	if doc == "[]" || doc == "{}" {
		if r.ContainsValue(doc) {
			return r.jsonMask()
		}
		return doc
	}
	if result, ok := r.redactJSON(doc); ok {
		return result
	}
	return r.Mask()
}

// matchCrossesDocuments reports a registered value that starts and ends on
// different sides of a document edge, which per-part redaction cannot see.
func (r *Redactor) matchCrossesDocuments(text string, docs []docSpan) bool {
	crosses, _ := documentEdgeWork(r.matchLengths(text, len(text)), docs)
	return crosses
}

func documentEdgeWork(lengths []int, docs []docSpan) (bool, int) {
	if len(lengths) == 0 {
		return false, 0
	}
	next, furthest, work := 0, 0, 0
	for _, doc := range docs {
		for _, edge := range [2]int{doc.start, doc.end} {
			work++
			for ; next < min(edge, len(lengths)); next++ {
				furthest = max(furthest, next+lengths[next])
				work++
			}
			if furthest > edge {
				return true, work
			}
		}
	}
	return false, work
}
