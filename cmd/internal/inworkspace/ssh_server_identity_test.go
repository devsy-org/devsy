package inworkspace

import (
	"os"
	"strconv"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/stretchr/testify/require"
)

func TestCheckIdentity(t *testing.T) {
	same := processIdentity{euid: 1000, ruid: 1000, egid: 1000, rgid: 1000}
	cases := []struct {
		name     string
		uid, gid int
		have     processIdentity
		ok       bool
	}{
		{"match", 1000, 1000, same, true},
		{"guard off", noRequiredID, noRequiredID, same, true},
		{"only uid", 1000, noRequiredID, same, true},
		{"uid mismatch", 1001, 1000, same, false},
		{"gid mismatch", 1000, 1001, same, false},
		{"root runtime", 1000, 1000, processIdentity{}, false},
		{"effective differs", 1000, 1000, processIdentity{1000, 0, 1000, 1000}, false},
		{"real gid differs", 1000, 1000, processIdentity{1000, 1000, 1000, 0}, false},
	}
	for _, tc := range cases {
		err := checkIdentity(tc.uid, tc.gid, tc.have)
		if tc.ok {
			require.NoError(t, err, tc.name)
			continue
		}
		require.ErrorContains(t, err, "identity mismatch", tc.name)
	}
}

func TestSSHServerRefusesBeforeServingOnIdentityMismatch(t *testing.T) {
	wrong := os.Getuid() + 1
	cmd := NewSSHServerCmd(&flags.GlobalFlags{})
	// An invalid token proves the guard runs before anything else is parsed.
	cmd.SetArgs([]string{
		names.Flag(names.Stdio),
		names.FlagValue(names.RequireUID, strconv.Itoa(wrong)),
		names.FlagValue(names.Token, "not-a-token"),
	})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true

	err := cmd.Execute()
	require.ErrorContains(t, err, "identity mismatch")
}

func TestSSHServerAcceptsMatchingIdentity(t *testing.T) {
	require.NoError(t, verifyIdentity(os.Getuid(), os.Getgid()))
	require.NoError(t, verifyIdentity(noRequiredID, noRequiredID))
}

func TestIdentityMismatchNamesRealAndEffectiveIDs(t *testing.T) {
	err := checkIdentity(1000, 1000, processIdentity{euid: 1000, ruid: 0, egid: 1000, rgid: 1000})

	require.ErrorContains(t, err, "euid=1000 ruid=0 egid=1000 rgid=1000")
}
