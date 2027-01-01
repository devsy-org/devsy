//go:build linux || darwin

package pool

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadAccepted(t *testing.T) {
	run, err := readAccepted(strings.NewReader(
		`{"type":"accepted","session":"p-a-aaaaaaaaaa","request_id":"work","existing":false}` + "\n",
	))
	require.NoError(t, err)
	require.Equal(t, detachedRun{Session: "p-a-aaaaaaaaaa", RequestID: "work"}, run)

	_, err = readAccepted(strings.NewReader(
		`{"type":"error","code":"pool_full","message":"pool capacity is full"}` + "\n"))
	require.ErrorContains(t, err, "pool_full")

	_, err = readAccepted(&bytes.Buffer{})
	require.ErrorContains(t, err, "before accepting")
}

func TestDetachRefusesPatchPath(t *testing.T) {
	cmd := newRunCmd(new(string))
	cmd.SetArgs([]string{"a", "--detach", "--patch", "out.patch"})
	cmd.SetErr(&bytes.Buffer{})
	require.ErrorContains(t, cmd.Execute(), "none of the others can be")
}
