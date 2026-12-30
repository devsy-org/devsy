package secretmask_test

import (
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/secretmask"
	"github.com/stretchr/testify/require"
)

func TestStreamingLongURLCredentials(t *testing.T) {
	const prefix = "clone https://"
	const suffix = "@example.com/repo.git failed\n"
	const want = prefix + "***" + suffix
	input := prefix + "oauth2:" + strings.Repeat("sample", 250) + suffix
	for _, size := range []int{1, 512, 1024, len(input)} {
		stream := secretmask.NewStreamingRedactor(secretmask.NewRedactor(nil))
		var output strings.Builder
		for start := 0; start < len(input); start += size {
			end := min(start+size, len(input))
			output.WriteString(stream.RedactChunk(input[start:end]))
		}
		output.WriteString(stream.Flush())
		require.Equal(t, want, output.String(), "bad URL masking with %d-byte writes", size)
	}
}

func TestStreamingLongURLPath(t *testing.T) {
	stream := secretmask.NewStreamingRedactor(secretmask.NewRedactor(nil))
	path := "https://example.com/" + strings.Repeat("public/", 150)
	got := stream.RedactChunk(path) + stream.RedactChunk("file.txt") + stream.Flush()
	require.Equal(t, path+"file.txt", got)
}
