//go:build !windows

package daemonsocket

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestListenUnixSaysWhenThePathIsTooLong(t *testing.T) {
	_, err := ListenUnix("/tmp/"+strings.Repeat("s", 200), 0o600)

	require.ErrorContains(t, err, "use a shorter path")
}
