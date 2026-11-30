package ptytest

import (
	"bufio"
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	lineHead = "abc"
	lineTail = "def"
)

func TestReadLineInto(t *testing.T) {
	const multibyte = "h\u00e9llo \u4e16\u754c"

	cases := []struct {
		name      string
		input     string
		want      string
		wantErr   error
		wantAfter string
	}{
		{"line feed", lineHead + "\n" + lineTail, lineHead, nil, lineTail},
		{"carriage return", lineHead + "\r" + lineTail, lineHead, nil, lineTail},
		{"carriage return and line feed", lineHead + "\r\n" + lineTail, lineHead, nil, lineTail},
		{
			"line feed then carriage return",
			lineHead + "\n\r" + lineTail,
			lineHead,
			nil,
			"\r" + lineTail,
		},
		{"two carriage returns", lineHead + "\r\r" + lineTail, lineHead, nil, "\r" + lineTail},
		{"empty line", "\n" + lineTail, "", nil, lineTail},
		{"multibyte runes", multibyte + "\n" + lineTail, multibyte, nil, lineTail},
		{"end of input before newline", lineHead, lineHead, io.EOF, ""},
		{"empty input", "", "", io.EOF, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rd := bufio.NewReader(strings.NewReader(tc.input))
			var buffer bytes.Buffer

			err := readLineInto(rd, &buffer)

			require.ErrorIs(t, err, tc.wantErr)
			require.Equal(t, tc.want, buffer.String())
			if tc.wantErr == nil {
				rest, readErr := io.ReadAll(rd)
				require.NoError(t, readErr)
				require.Equal(t, tc.wantAfter, string(rest))
			}
		})
	}
}
