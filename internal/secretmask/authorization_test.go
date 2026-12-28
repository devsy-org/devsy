package secretmask_test

import (
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/secretmask"
	"github.com/stretchr/testify/require"
)

func TestStreamingAuthorization(t *testing.T) {
	headers := []string{"Authorization: Bearer ", "authorization=Basic\t", "Authorization:  BASIC "}
	for _, header := range headers {
		input := "request " + header + "sample-data, status=200\n"
		want := "request " + header + "***, status=200\n"
		base := secretmask.NewRedactor(nil)
		for split := 0; split <= len(input); split++ {
			stream := secretmask.NewStreamingRedactor(base)
			got := stream.RedactChunk(input[:split]) + stream.RedactChunk(input[split:])
			got += stream.Flush()
			require.Equal(t, want, got, "split %d", split)
		}
		stream := secretmask.NewStreamingRedactor(base)
		var output strings.Builder
		for i := range len(input) {
			output.WriteString(stream.RedactChunk(input[i : i+1]))
		}
		require.Equal(t, want, output.String()+stream.Flush())
	}
}
