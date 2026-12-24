package redact

import (
	"bytes"
	"encoding/json"
)

// valueSpec describes the value a "value" or "attr" case passes in. The
// text of string, bytes, raw_json, error and stringer values is the case
// input; map, string_map, slice, struct and http_header values come from
// the json field.
type valueSpec struct {
	Type  string            `json:"type"`
	JSON  any               `json:"json"`
	Bytes map[string]string `json:"bytes"`
	Pad   *padSpec          `json:"pad"`
}

// padSpec adds one string field of repeated z bytes to a map value.
type padSpec struct {
	Key   string `json:"key"`
	Bytes int    `json:"bytes"`
}

func (c *corpusCase) expandValue() error {
	if len(c.Value) == 0 {
		return nil
	}
	spec, err := parseValueSpec(c.Value)
	if err != nil {
		return err
	}
	expanded, err := expandTree(spec.JSON)
	if err != nil {
		return err
	}
	spec.JSON = expanded
	for key, text := range spec.Bytes {
		if spec.Bytes[key], err = expandPlaceholders(text); err != nil {
			return err
		}
	}
	c.Value, err = json.Marshal(spec)
	return err
}

// parseValueSpec keeps numbers exact so large integers survive the round trip.
func parseValueSpec(raw json.RawMessage) (valueSpec, error) {
	var spec valueSpec
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	err := decoder.Decode(&spec)
	return spec, err
}

func expandTree(tree any) (any, error) {
	switch t := tree.(type) {
	case string:
		return expandPlaceholders(t)
	case []any:
		for i := range t {
			var err error
			if t[i], err = expandTree(t[i]); err != nil {
				return nil, err
			}
		}
	case map[string]any:
		for key := range t {
			var err error
			if t[key], err = expandTree(t[key]); err != nil {
				return nil, err
			}
		}
	}
	return tree, nil
}
