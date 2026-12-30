package goal

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVerificationRequirements(t *testing.T) {
	commit := strings.Repeat("a", 64)
	v := Verification{Matches: true, Outcome: OutcomeRejected, Commit: commit}
	require.True(t, v.Accepts(false, ""))
	require.False(t, v.Accepts(true, ""))
	require.False(t, v.Accepts(false, commit))
	v.Outcome = OutcomeDelivered
	require.True(t, v.Accepts(true, commit))
	require.False(t, v.Accepts(false, strings.Repeat("b", 40)))
	v.Matches = false
	require.False(t, v.Accepts(true, commit))
	require.False(t, v.Accepts(false, ""))
}
