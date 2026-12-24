package secretmask

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMaskTokens(t *testing.T) {
	token := "ghp_" + strings.Repeat("a", 36)
	require.Equal(t, "clone with *** failed", MaskTokens("clone with "+token+" failed"))
}
