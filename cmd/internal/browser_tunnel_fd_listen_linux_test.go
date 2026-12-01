//go:build linux

package cmdinternal

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestTCPListenerProtocols(t *testing.T) {
	require.True(t, isTCPListenerProtocol(unix.IPPROTO_TCP))
	require.True(t, isTCPListenerProtocol(unix.IPPROTO_MPTCP))
	require.False(t, isTCPListenerProtocol(unix.IPPROTO_SCTP))
}
