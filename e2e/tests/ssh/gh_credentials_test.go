package ssh

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVerifyGHChecksum(t *testing.T) {
	const filename = "gh_synthetic_linux_amd64.tar.gz"
	const sums = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad  " + filename + "\n"
	require.NoError(t, verifyGHChecksum([]byte("abc"), sums, filename))
	require.EqualError(t,
		verifyGHChecksum([]byte("changed"), sums, filename),
		"checksum mismatch for "+filename,
	)
	require.EqualError(t,
		verifyGHChecksum([]byte("abc"), "synthetic-checksum-response", filename),
		"checksum mismatch for "+filename,
	)
}
