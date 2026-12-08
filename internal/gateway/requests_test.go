package gateway

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func TestSessionRequestPayloadBounds(t *testing.T) {
	big := make([]byte, maxExecPayload+1)
	cases := []struct {
		name    string
		kind    string
		payload []byte
		ok      bool
	}{
		{"exec ok", reqExec, ssh.Marshal(stringPayload{Value: "ls -l"}), true},
		{"exec oversize", reqExec, big, false},
		{"exec truncated", reqExec, []byte{0, 0, 0, 9, 'a'}, false},
		{"exec nul", reqExec, ssh.Marshal(stringPayload{Value: "a\x00b"}), false},
		{"shell payload", reqShell, []byte{1}, false},
		{"shell ok", reqShell, nil, true},
		{"sftp", reqSubsystem, ssh.Marshal(stringPayload{Value: testSFTP}), true},
		{"other subsystem", reqSubsystem, ssh.Marshal(stringPayload{Value: "x"}), false},
		{"pty oversize", reqPty, make([]byte, maxPtyPayload+1), false},
		{"pty ok", reqPty, ssh.Marshal(ptyPayload{Term: "xterm", Columns: 80, Rows: 24}), true},
		{
			"pty huge size",
			reqPty,
			ssh.Marshal(ptyPayload{Term: "xterm", Columns: 1 << 30}),
			false,
		},
		{"pty long term", reqPty, ssh.Marshal(ptyPayload{Term: strings.Repeat("a", 65)}), false},
		{
			"pty modes",
			reqPty,
			ssh.Marshal(ptyPayload{Term: "a", Modes: strings.Repeat("x", maxPtyModes+1)}),
			false,
		},
		{
			"window ok",
			reqWindowChange,
			ssh.Marshal(struct{ A, B, C, D uint32 }{80, 24, 0, 0}),
			true,
		},
		{"window short", reqWindowChange, []byte{1, 2, 3}, false},
		{
			"window huge",
			reqWindowChange,
			ssh.Marshal(struct{ A, B, C, D uint32 }{1 << 30, 1, 1, 1}),
			false,
		},
		{"signal ok", reqSignal, ssh.Marshal(stringPayload{Value: testTermSig}), true},
		{"signal bad", reqSignal, ssh.Marshal(stringPayload{Value: "STOP"}), false},
		{"env oversize", reqEnv, make([]byte, maxEnvPayload+1), false},
		{"env ok", reqEnv, ssh.Marshal(envPayload{Name: "LC_TIME", Value: "C"}), true},
		{"env path", reqEnv, ssh.Marshal(envPayload{Name: "PATH", Value: "/x"}), false},
		{"unknown", "x11-req", nil, false},
		{"agent", "auth-agent-req@openssh.com", nil, false},
	}
	for _, tc := range cases {
		err := validateSessionRequest(tc.kind, tc.payload)
		if tc.ok {
			require.NoError(t, err, tc.name)
		} else {
			require.Error(t, err, tc.name)
		}
	}
}
