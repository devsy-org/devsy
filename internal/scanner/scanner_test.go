package scanner_test

import (
	"strings"
	"testing"
	"testing/iotest"

	"github.com/devsy-org/devsy/internal/scanner"
	"github.com/stretchr/testify/require"
)

func TestNewScannerPreservesLinesAcrossReads(t *testing.T) {
	reader := iotest.OneByteReader(strings.NewReader("first\n\nprogress\rupdated\nlast"))
	scan := scanner.NewScanner(reader)

	var lines []string
	for scan.Scan() {
		lines = append(lines, scan.Text())
	}

	require.NoError(t, scan.Err())
	require.Equal(t, []string{"first", "", "progress\rupdated", "last"}, lines)
}

func TestNewScannerAcceptsLinesLargerThanDefaultBuffer(t *testing.T) {
	line := strings.Repeat("x", 96*1024)
	scan := scanner.NewScanner(strings.NewReader(line + "\nnext\n"))

	require.True(t, scan.Scan())
	require.Equal(t, line, scan.Text())
	require.True(t, scan.Scan())
	require.Equal(t, "next", scan.Text())
	require.False(t, scan.Scan())
	require.NoError(t, scan.Err())
}
