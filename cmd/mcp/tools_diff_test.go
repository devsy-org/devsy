package mcp

import (
	"strings"
	"testing"
	"unicode/utf8"

	comparecmd "github.com/devsy-org/devsy/cmd/compare"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/devsy-org/devsy/internal/compare"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHeadBufferBoundsWrites(t *testing.T) {
	buffer := &agenttask.DiffBuffer{Limit: 4}
	written, err := buffer.Write([]byte("abc"))
	require.NoError(t, err)
	assert.Equal(t, 3, written)
	written, err = buffer.Write([]byte("def"))
	require.NoError(t, err)
	assert.Equal(t, 3, written)
	written, err = buffer.Write([]byte("ghi"))
	require.NoError(t, err)
	assert.Equal(t, 3, written)
	assert.Equal(t, "abcd", buffer.String())
}

func TestClipDiffReportsTruncationAndPreservesUTF8(t *testing.T) {
	exact := strings.Repeat("a", maxCompareDiffBytes)
	const marker = "\n... diff cut at 200 KiB"
	assert.Equal(t, diffOutput{Diff: exact}, clipDiff(exact))
	assert.Equal(t, diffOutput{Diff: marker}, clipDiff(marker))
	assert.Equal(t, diffOutput{Diff: "No difference."}, clipDiff(""))
	assert.Equal(t, diffOutput{Diff: exact + marker, Truncated: true}, clipDiff(exact+"b"))

	prefix := exact[:maxCompareDiffBytes-1]
	got := clipDiff(prefix + "é")
	assert.True(t, got.Truncated)
	assert.True(t, utf8.ValidString(got.Diff))
	assert.Equal(t, prefix+marker, got.Diff)

	buffer := &agenttask.DiffBuffer{Limit: maxCompareDiffBytes + 1}
	_, err := buffer.Write([]byte(prefix + "界"))
	require.NoError(t, err)
	review := agentReviewOutput{diffOutput: clipDiff(buffer.String())}
	text, ok := jsonText(review).Content[0].(*sdkmcp.TextContent)
	require.True(t, ok)
	assert.Contains(t, text.Text, `"truncated": true`)
	assert.Contains(t, text.Text, `"diff": "`+prefix+`\n... diff cut at 200 KiB"`)
}

func TestReviewTreeOnlyForACompleteSingleCandidate(t *testing.T) {
	candidate := &compare.Candidate{Tree: strings.Repeat("a", 40), State: compare.StateChanged}
	const patch = "diff --git a/one b/one\n+line"
	assert.Equal(t, candidate.Tree, reviewedDiff(candidate, nil, patch).Tree)
	assert.Empty(t, reviewedDiff(candidate, candidate, patch).Tree)
	for _, text := range []string{
		"", patch + "\nBinary files a/a and b/a differ", patch + "\x1b",
		strings.Repeat("s", maxCompareDiffBytes+1),
	} {
		assert.Empty(t, reviewedDiff(candidate, nil, text).Tree)
	}
	candidate.Unsaved = true
	assert.Empty(t, reviewedDiff(candidate, nil, patch).Tree)
}

func TestCompareDiffKeepsPlainText(t *testing.T) {
	const candidateID = "unchanged"
	t.Setenv("DEVSY_HOME", t.TempDir())
	store, err := comparecmd.OpenStore(&flags.GlobalFlags{})
	require.NoError(t, err)
	require.NoError(t, store.Save(&compare.Comparison{
		Name: "review", Candidates: []*compare.Candidate{{ID: candidateID}},
	}))
	client := connectServer(t.Context(), t)
	result, err := client.CallTool(t.Context(), &sdkmcp.CallToolParams{
		Name: "compare_diff", Arguments: compareDiffInput{Name: "review", Candidate: candidateID},
	})
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.Len(t, result.Content, 1)
	text, ok := result.Content[0].(*sdkmcp.TextContent)
	require.True(t, ok)
	assert.Equal(t, "No difference.", text.Text)
}
