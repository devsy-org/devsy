package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLineTailKeepsTheLastLines(t *testing.T) {
	for _, tc := range []struct {
		writes  []string
		lines   int
		want    string
		dropped bool
	}{
		{[]string{"one\ntwo\nthree\n"}, 2, "two\nthree\n", true},
		{[]string{"one\ntw", "o\nthree"}, 1, "three", true},
		{[]string{"one\n"}, 5, "one\n", false},
		{[]string{"one\ntwo\n"}, 2, "one\ntwo\n", false},
		{[]string{""}, 5, "", false},
	} {
		recent := &lineTail{lines: tc.lines}
		for _, text := range tc.writes {
			_, _ = recent.Write([]byte(text))
		}
		assert.Equal(t, tc.want, string(recent.data))
		assert.Equal(t, tc.dropped, recent.dropped)
	}
}
