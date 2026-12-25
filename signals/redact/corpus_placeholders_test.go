package redact

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// canarySuffix ends every canary so fixtures never hold a secret-shaped value.
const canarySuffix = "q7Zk4mP2xW9v"

var placeholderPattern = regexp.MustCompile(`\{\{(\w+):([^{}]*)\}\}`)

// expandPlaceholders evaluates {{fn:arg}} placeholders, innermost first.
func expandPlaceholders(text string) (string, error) {
	for {
		var failure error
		next := placeholderPattern.ReplaceAllStringFunc(text, func(match string) string {
			parts := placeholderPattern.FindStringSubmatch(match)
			value, err := evalPlaceholder(parts[1], parts[2])
			if err != nil {
				failure = err
				return match
			}
			return value
		})
		if failure != nil {
			return "", failure
		}
		if next == text {
			return text, nil
		}
		text = next
	}
}

func evalPlaceholder(name, arg string) (string, error) {
	if name == "canary" {
		return "cnry-" + arg + "-" + canarySuffix, nil
	}
	if value, ok := encodePlaceholder(name, arg); ok {
		return value, nil
	}
	if value, ok := alignedPlaceholder(name, arg); ok {
		return value, nil
	}
	if value, ok := slicePlaceholder(name, arg); ok {
		return value, nil
	}
	switch name {
	case "stars":
		return repeatPlaceholder("*", arg)
	case "masklines":
		return repeatPlaceholder(defaultMask+"\n", arg)
	}
	return "", fmt.Errorf("unknown placeholder function %q", name)
}

func encodePlaceholder(name, arg string) (string, bool) {
	encode, ok := placeholderEncoders[name]
	if !ok {
		return "", false
	}
	return encode(arg), true
}

var placeholderEncoders = map[string]func(string) string{
	"b64":       func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) },
	"b64raw":    func(s string) string { return base64.RawStdEncoding.EncodeToString([]byte(s)) },
	"b64u":      func(s string) string { return base64.URLEncoding.EncodeToString([]byte(s)) },
	"b64uraw":   func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) },
	"urlq":      url.QueryEscape,
	"urlp":      url.PathEscape,
	"urlplower": func(s string) string { return lowerPercent(url.PathEscape(s)) },
	"goquote": func(s string) string {
		quoted := strconv.Quote(s)
		return quoted[1 : len(quoted)-1]
	},
}

func lowerPercent(text string) string {
	out := []byte(text)
	for i := 0; i+2 < len(out); i++ {
		if out[i] == '%' && isHexDigit(out[i+1]) && isHexDigit(out[i+2]) {
			out[i+1] = lowerHexByte(out[i+1])
			out[i+2] = lowerHexByte(out[i+2])
			i += 2
		}
	}
	return string(out)
}

func lowerHexByte(b byte) byte {
	if b >= 'A' && b <= 'F' {
		return b + 'a' - 'A'
	}
	return b
}

// alignedPlaceholder builds base64 of "x"*k + arg + "tail" (embedK, embeduK)
// and the substring of it that depends only on arg (stableK, stableuK).
func alignedPlaceholder(name, arg string) (string, bool) {
	for _, pad := range []int{1, 2} {
		suffix := strconv.Itoa(pad)
		switch name {
		case "embed" + suffix:
			return encodeAligned(base64.StdEncoding, arg, pad, false), true
		case "embedu" + suffix:
			return encodeAligned(base64.URLEncoding, arg, pad, false), true
		case "stable" + suffix:
			return encodeAligned(base64.StdEncoding, arg, pad, true), true
		case "stableu" + suffix:
			return encodeAligned(base64.URLEncoding, arg, pad, true), true
		}
	}
	return "", false
}

func encodeAligned(enc *base64.Encoding, arg string, pad int, stableOnly bool) string {
	if !stableOnly {
		return enc.EncodeToString([]byte(strings.Repeat("x", pad) + arg + "tail"))
	}
	full := enc.WithPadding(base64.NoPadding).EncodeToString([]byte(strings.Repeat("x", pad) + arg))
	return full[(pad*8+5)/6 : (pad+len(arg))*8/6]
}

// repeatPlaceholder keeps long repetitions out of the fixture.
func repeatPlaceholder(text, arg string) (string, error) {
	count, err := strconv.Atoi(arg)
	if err != nil || count < 0 {
		return "", fmt.Errorf("bad repeat count %q", arg)
	}
	return strings.Repeat(text, count), nil
}

func slicePlaceholder(name, arg string) (string, bool) {
	switch name {
	case "head8":
		return arg[:min(8, len(arg))], true
	case "tail8":
		return arg[max(0, len(arg)-8):], true
	}
	return "", false
}

func (c *corpusCase) expandAll() error {
	if err := c.expandValue(); err != nil {
		return err
	}
	fields := []*string{&c.Input, &c.Key, &c.Message}
	if c.Generate != nil {
		fields = append(fields, &c.Generate.Prefix, &c.Generate.Suffix)
	}
	lists := [][]string{c.Registered, c.MustNotContain, c.MustContain, c.MustAppearOnce, c.Groups}
	for _, list := range lists {
		for i := range list {
			fields = append(fields, &list[i])
		}
	}
	for key, value := range c.Env {
		expanded, err := expandPlaceholders(value)
		if err != nil {
			return err
		}
		c.Env[key] = expanded
	}
	fields = appendOptionalFields(fields, c.Expect, c.ExpectPrefix)
	return expandFields(fields)
}

func appendOptionalFields(fields []*string, optional ...*string) []*string {
	for _, field := range optional {
		if field != nil {
			fields = append(fields, field)
		}
	}
	return fields
}

func expandFields(fields []*string) error {
	for _, field := range fields {
		expanded, err := expandPlaceholders(*field)
		if err != nil {
			return err
		}
		*field = expanded
	}
	return nil
}
