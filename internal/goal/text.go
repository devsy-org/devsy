package goal

import (
	"slices"
	"strings"

	"golang.org/x/net/html"
)

var unseenElements = []string{"script", "style", "noscript", "template"}

func pageText(body string) string {
	tokens := html.NewTokenizer(strings.NewReader(body))
	var words []string
	hidden := 0
	for {
		kind := tokens.Next()
		if kind == html.ErrorToken {
			return strings.Join(words, " ")
		}
		if kind == html.TextToken && hidden == 0 {
			words = append(words, strings.Fields(string(tokens.Text()))...)
		}
		hidden += depthChange(kind, tokens)
	}
}

func depthChange(kind html.TokenType, tokens *html.Tokenizer) int {
	if kind != html.StartTagToken && kind != html.EndTagToken {
		return 0
	}
	if name, _ := tokens.TagName(); !isUnseen(string(name)) {
		return 0
	}
	if kind == html.StartTagToken {
		return 1
	}
	return -1
}

func isUnseen(name string) bool { return slices.Contains(unseenElements, name) }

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
