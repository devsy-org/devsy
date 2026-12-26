package clierr

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestClassifySSHConnection(t *testing.T) {
	tests := map[string]struct {
		err  error
		code Code
	}{
		"dial": {
			&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")},
			CodeSSHUnreachable,
		},
		"authentication": {
			errors.New("ssh: handshake failed: ssh: unable to authenticate"),
			CodeSSHAuthFailed,
		},
		"host key": {
			fmt.Errorf("ssh: handshake failed: %w", &knownhosts.KeyError{}),
			CodeSSHHostKey,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			classified := ClassifySSHConnection(test.err)

			var cliErr *CLIError
			require.ErrorAs(t, classified, &cliErr)
			assert.Equal(t, test.code, cliErr.Code)
			assert.NotEmpty(t, cliErr.Hint)
			assert.Equal(t, test.err.Error(), cliErr.Message)
			assert.ErrorIs(t, classified, test.err)
		})
	}
}

func TestClassifySSHConnectionLeavesOtherErrors(t *testing.T) {
	require.NoError(t, ClassifySSHConnection(nil))
	assert.Equal(t, context.Canceled, ClassifySSHConnection(context.Canceled))

	already := NewWorkspaceNotFound("missing")
	assert.Same(t, already, ClassifySSHConnection(already))
}
