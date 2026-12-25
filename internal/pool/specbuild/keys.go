package specbuild

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode"

	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
)

// The standardized input has already passed JSONC syntax and depth checks.
func checkUniqueKeys(data []byte, field string) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return scanValue(dec, field)
}

func scanValue(dec *json.Decoder, field string) error {
	token, err := dec.Token()
	if err != nil {
		return refused(field)
	}
	switch token {
	case json.Delim('{'):
		if err := scanObject(dec, field); err != nil {
			return err
		}
	case json.Delim('['):
		if err := scanArray(dec, field); err != nil {
			return err
		}
	default:
		return nil
	}
	if _, err := dec.Token(); err != nil {
		return refused(field)
	}
	return nil
}

func scanArray(dec *json.Decoder, field string) error {
	for dec.More() {
		if err := scanValue(dec, field); err != nil {
			return err
		}
	}
	return nil
}

func scanObject(dec *json.Decoder, field string) error {
	seen := make(map[string]struct{})
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return refused(field)
		}
		key = strings.Map(foldKeyRune, key)
		if _, exists := seen[key]; exists {
			return &spawnpolicy.Refusal{Reason: spawnpolicy.ReasonDuplicateKey, Field: field}
		}
		seen[key] = struct{}{}
		if err := scanValue(dec, field); err != nil {
			return err
		}
	}
	return nil
}

// Use the smallest rune in the simple-fold orbit, as encoding/json does.
func foldKeyRune(r rune) rune {
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}
