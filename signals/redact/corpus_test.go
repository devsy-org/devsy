package redact

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	corpusDir        = "../fixtures/redact"
	exhaustiveLimit  = 4 << 10
	seededSplitCount = 64
)

type generateSpec struct {
	Prefix string `json:"prefix"`
	Pad    string `json:"pad"`
	Bytes  int    `json:"bytes"`
	Suffix string `json:"suffix"`
}

type corpusCase struct {
	Name           string            `json:"name"`
	Rule           string            `json:"rule"`
	Mode           string            `json:"mode"`
	Input          string            `json:"input"`
	InputB64       string            `json:"input_b64"`
	Generate       *generateSpec     `json:"generate"`
	Registered     []string          `json:"registered"`
	Env            map[string]string `json:"env"`
	Splits         [][]int           `json:"splits"`
	AllSplits      bool              `json:"all_splits"`
	MustNotContain []string          `json:"must_not_contain"`
	MustContain    []string          `json:"must_contain"`
	MustAppearOnce []string          `json:"must_appear_once"`
	Expect         *string           `json:"expect"`
	ExpectPrefix   *string           `json:"expect_prefix"`
	ExpectInput    bool              `json:"expect_input"`
	ValidJSON      bool              `json:"valid_json"`
	Key            string            `json:"key"`
	Groups         []string          `json:"groups"`
	Message        string            `json:"message"`
	Value          json.RawMessage   `json:"value"`
}

func (c *corpusCase) input() (string, error) {
	switch {
	case c.Generate != nil:
		g := c.Generate
		return g.Prefix + strings.Repeat(g.Pad, g.Bytes) + g.Suffix, nil
	case c.InputB64 != "":
		raw, err := base64.StdEncoding.DecodeString(c.InputB64)
		return string(raw), err
	default:
		return c.Input, nil
	}
}

func clip(text string) string {
	const limit = 400
	if len(text) <= limit {
		return text
	}
	return fmt.Sprintf(
		"%s ... [%d bytes] ... %s",
		text[:limit/2],
		len(text),
		text[len(text)-limit/2:],
	)
}

func streamOutput(s *chunkStream, chunks []string) string {
	var out strings.Builder
	for _, chunk := range chunks {
		out.WriteString(s.RedactChunk(chunk))
	}
	out.WriteString(s.Flush())
	return out.String()
}

// seededOffsets is a 32-bit linear congruential generator so a port in another
// language picks the same offsets.
func seededOffsets(size, count int) []int {
	modulus := uint(size + 1)
	state := uint32(1)
	offsets := make([]int, 0, count)
	for range count {
		state = state*1664525 + 1013904223
		offsets = append(offsets, int(uint(state)%modulus))
	}
	return offsets
}
