package redact

import (
	"strings"
	"testing"
)

const overlongMask = `"***"`

func TestDiagnosticOverlongMaskAndResume(t *testing.T) {
	t.Parallel()
	line := strings.Repeat("text ", streamLineLimit/5+1)
	tests := []struct{ name, input, want string }{
		{"plain", line, overlongMask},
		{"resume", line + "\noutside", overlongMask + "\noutside"},
		{"quoted bracket", line + `"["` + "\r\noutside", overlongMask + "\r\noutside"},
		{"framed record", line + " {\n\"note\":\"public\"\n}\noutside", overlongMask + "\noutside"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkOverlongSplits(t, tc.input, tc.want, len(line))
		})
	}
}

func checkOverlongSplits(t *testing.T, input, want string, prefix int) {
	t.Helper()
	cuts := []int{
		0,
		streamLineLimit - 1,
		streamLineLimit,
		streamLineLimit + 1,
		min(prefix+1, len(input)),
		len(input),
	}
	for _, cut := range cuts {
		checkDiagnosticChunks(t, []string{input[:cut], input[cut:]}, want)
	}
	checkDiagnosticChunks(t, chunksOf(input, 257), want)
}

func TestDiagnosticOverlongDropsBufferedText(t *testing.T) {
	t.Parallel()
	stream := diagnosticFixture(t)
	chunk := strings.Repeat("a", streamLineLimit)
	for i := range 32 {
		if got := stream.RedactChunk(chunk); got != "" {
			t.Fatalf("chunk %d emitted before the line ended", i)
		}
		if i > 0 && (cap(stream.line) != 0 || cap(stream.held) != 0) {
			t.Fatalf("chunk %d retained overlong line text", i)
		}
	}
	if got := stream.Flush(); got != overlongMask {
		t.Fatalf("after flush: got %q", clip(got))
	}
}

func BenchmarkDiagnosticOverlongPlain(b *testing.B) {
	for _, tc := range []struct {
		name string
		size int
	}{{"128KiB", streamLineLimit * 2}, {"2MiB", streamLineLimit * 32}, {"16MiB", streamLineLimit * 256}} {
		line := strings.Repeat("p", tc.size)
		benchOverlongChunks(b, tc.name+"/single", []string{line}, tc.size)
		benchOverlongChunks(b, tc.name+"/split", chunksOf(line, 4096), tc.size)
	}
}

func benchOverlongChunks(b *testing.B, name string, chunks []string, size int) {
	b.Helper()
	b.Run(name, func(b *testing.B) {
		stream, err := newDiagnosticStream(nil)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.SetBytes(int64(size))
		for b.Loop() {
			streamOutput(stream, chunks)
		}
	})
}
