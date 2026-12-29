package agenttask

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoginWindowMatchesTheEndOfTheLog(t *testing.T) {
	var log bytes.Buffer
	writer := newLineWriter(&log, nil)
	writer.tail = make([]byte, 0, tailBytes)
	lines := []string{
		strings.Repeat("before\n", tailBytes/4),
		strings.Repeat("x", tailBytes+5) + "\n",
		strings.Repeat("after\n", tailBytes/3),
		"last line",
	}
	for _, line := range lines {
		_, err := io.WriteString(writer, line)
		require.NoError(t, err)
	}
	writer.Flush()
	require.Equal(t, strings.Join(lines, ""), log.String())
	require.Equal(t, log.Bytes()[log.Len()-tailBytes:], writer.tail)
	require.Equal(t, "last line", writer.last)
}

func TestLoginWindowBoundary(t *testing.T) {
	const message = "Not logged in"
	state := &State{LoginText: []string{message}}
	for _, extra := range []int{0, 1} {
		writer := newLineWriter(io.Discard, nil)
		writer.tail = make([]byte, 0, tailBytes)
		_, err := io.WriteString(writer, message+"\n")
		require.NoError(t, err)
		_, err = io.WriteString(writer, strings.Repeat("a", tailBytes-len(message)-1+extra))
		require.NoError(t, err)
		writer.Flush()
		require.Equal(t, extra == 0, notSignedIn(state, 1, string(writer.tail)))
	}
}

func BenchmarkAgentOutputWindow(b *testing.B) {
	chunk := bytes.Repeat([]byte("compiling a package\n"), 1024)
	b.SetBytes(int64(len(chunk)))
	b.ReportAllocs()
	for b.Loop() {
		writer := newLineWriter(io.Discard, nil)
		writer.tail = make([]byte, 0, tailBytes)
		_, _ = writer.Write(chunk)
		writer.Flush()
	}
}
