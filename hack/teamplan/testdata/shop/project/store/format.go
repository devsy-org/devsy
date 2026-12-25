package store

import (
	"fmt"
	"strings"
)

var Formats = []string{"text"}

func Render(format string, items []Item) (string, error) {
	switch format {
	case "text":
		return renderText(items), nil
	}
	return "", fmt.Errorf("unknown format %q", format)
}

func renderText(items []Item) string {
	var b strings.Builder
	for _, item := range items {
		fmt.Fprintf(&b, "%s x%d\n", item.Name, item.Qty)
	}
	return b.String()
}
