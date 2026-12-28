package secretmask

import (
	"regexp"
	"strings"
)

var partialAuthorization = regexp.MustCompile(
	`(?i)authorization\s*(?:[:=]\s*(?:b|ba|bas|basi|basic\s*|be|bea|bear|beare|bearer\s*)?)?$`,
)

type authorizationStream struct {
	prefix  string
	masking bool
}

func (a *authorizationStream) write(text string) string {
	if a.masking {
		end := strings.IndexAny(text, " \t\r\n\f,")
		if end < 0 {
			return ""
		}
		text = text[end:]
		a.masking = false
	}
	text = a.prefix + text
	var out strings.Builder
	for {
		match := authorizationPattern.FindStringSubmatchIndex(text)
		if match == nil {
			break
		}
		out.WriteString(text[:match[3]])
		out.WriteString(redactMask)
		text = text[match[1]:]
		a.masking = text == ""
	}
	cut := authorizationBoundary(text)
	a.prefix = text[cut:]
	if out.Len() == 0 {
		return text[:cut]
	}
	out.WriteString(text[:cut])
	return out.String()
}

func authorizationBoundary(text string) int {
	if match := partialAuthorization.FindStringIndex(text); match != nil {
		return match[0]
	}
	const name = "authorization"
	for n := min(len(text), len(name)-1); n > 0; n-- {
		if strings.EqualFold(text[len(text)-n:], name[:n]) {
			return len(text) - n
		}
	}
	return len(text)
}
