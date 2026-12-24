package redact

import (
	"encoding/json"
	"strings"
)

type pemKeyScope struct {
	reserved map[string]bool
	alias    string
}

func (s *jsonSanitizer) maskCompositePEM(text string) string {
	if !mayHoldEscapedPEM(text) {
		return text
	}
	return s.maskPEMTokens(text, reservePEMKeys(text))
}

func reservePEMKeys(text string) map[int]*pemKeyScope {
	keys := make(map[int]*pemKeyScope)
	var scopes []*pemKeyScope
	walkJSONTokens(text, func(start, end int) bool {
		switch text[start] {
		case '{':
			scopes = append(scopes, &pemKeyScope{reserved: make(map[string]bool)})
		case '}':
			scopes = scopes[:len(scopes)-1]
		case '"':
			if strings.HasPrefix(strings.TrimLeft(text[end:], " \t\r\n"), ":") {
				scope := scopes[len(scopes)-1]
				scope.reserved[jsonTokenString(text[start:end])] = true
				keys[start] = scope
			}
		}
		return true
	})
	return keys
}

func (s *jsonSanitizer) pemKeyMask(scope *pemKeyScope, mask string) string {
	if scope == nil {
		return mask
	}
	if scope.alias == "" && scope.reserved[s.r.Mask()] {
		scope.alias = s.encodePEMKeyAlias(scope)
	}
	if scope.alias == "" {
		return mask
	}
	s.charge(len(scope.alias) - len(mask))
	return scope.alias
}

func (s *jsonSanitizer) encodePEMKeyAlias(scope *pemKeyScope) string {
	name, ok := unusedKeyWithin(
		s.r.Mask(),
		scope.reserved,
		make(map[string]int),
		func(size int) bool {
			return size <= s.left
		},
	)
	if !ok {
		s.left = -1
		return ""
	}
	raw, _ := json.Marshal(name)
	return string(raw)
}
