package goal

import (
	"html"
	"regexp"
	"strings"
)

var (
	hiddenBlocks = regexp.MustCompile(`(?is)<(script|style|noscript|template)\b.*?</(script|style|noscript|template)\s*>|<!--.*?-->`)
	anyTag       = regexp.MustCompile(`(?s)<[^>]*>`)
)

func pageText(body string) string {
	text := hiddenBlocks.ReplaceAllString(body, " ")
	text = anyTag.ReplaceAllString(text, " ")
	return strings.Join(strings.Fields(html.UnescapeString(text)), " ")
}

func firstDifference(before, after string) string {
	old, now := strings.Fields(before), strings.Fields(after)
	at := 0
	for at < len(old) && at < len(now) && old[at] == now[at] {
		at++
	}
	window := func(words []string) string {
		start, end := max(at-3, 0), min(at+6, len(words))
		return strings.Join(words[start:end], " ")
	}
	return "was \"" + window(old) + "\", now \"" + window(now) + "\""
}
